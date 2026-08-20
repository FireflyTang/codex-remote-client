package tailnet

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tailscale.com/ipn/ipnstate"
)

type fakeServer struct {
	startErr error
	upErr    error
	dialErr  error
	status   *ipnstate.Status
	started  bool
	closed   bool
	dials    []string
	peer     net.Conn
}

func (f *fakeServer) Start() error {
	f.started = true
	return f.startErr
}

func (f *fakeServer) Up(context.Context) (*ipnstate.Status, error) {
	return f.status, f.upErr
}

func (f *fakeServer) Dial(_ context.Context, network, address string) (net.Conn, error) {
	f.dials = append(f.dials, network+" "+address)
	if f.dialErr != nil {
		return nil, f.dialErr
	}
	client, peer := net.Pipe()
	f.peer = peer
	return client, nil
}

func (f *fakeServer) Close() error {
	f.closed = true
	if f.peer != nil {
		_ = f.peer.Close()
	}
	return nil
}

func TestConfigValidationAndDefaults(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatal("expected hostname validation error")
	}
	if _, err := New(Config{Hostname: "client"}); err == nil {
		t.Fatal("expected state directory validation error")
	}
	s, err := New(Config{Hostname: "client", StateDir: t.TempDir(), Logger: log.New(io.Discard, "", 0)})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Status(); got.State != StateStopped || got.Hostname != "client" {
		t.Fatalf("unexpected status: %+v", got)
	}
	if got := DefaultHostname(); got == "" || strings.ContainsAny(got, " _/") {
		t.Fatalf("invalid default hostname %q", got)
	}
	stateDir, err := DefaultStateDir()
	if err != nil || !strings.HasSuffix(stateDir, filepath.Join("codex-remote-client", "tsnet")) {
		t.Fatalf("DefaultStateDir() = %q, %v", stateDir, err)
	}
}

func TestLifecycleAuthPersistenceAndDial(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	var shown string
	fake := &fakeServer{status: &ipnstate.Status{TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.7")}}}
	s, err := New(Config{
		Hostname:  "client",
		StateDir:  stateDir,
		Logger:    log.New(io.Discard, "", 0),
		OnAuthURL: func(url string) { shown = url },
	})
	if err != nil {
		t.Fatal(err)
	}
	s.newServer = func(_ Config, logf func(string, ...any)) embeddedServer {
		logf("To authenticate, visit https://login.tailscale.com/test-token")
		return fake
	}

	if _, err := s.DialContext(context.Background(), "tcp", "host:80"); err == nil {
		t.Fatal("DialContext unexpectedly worked before readiness")
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !fake.started || shown != "https://login.tailscale.com/test-token" {
		t.Fatalf("start/auth callback: started=%v shown=%q", fake.started, shown)
	}
	if got := s.Status(); got.State != StateAuthRequired || got.AuthURL == "" {
		t.Fatalf("auth-required status = %+v", got)
	}
	if info, err := os.Stat(stateDir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("state directory mode: info=%v err=%v", info, err)
	}
	if err := s.WaitReady(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := s.Status(); got.State != StateReady || got.AuthURL != "" || len(got.TailnetIPs) != 1 {
		t.Fatalf("ready status = %+v", got)
	}
	conn, err := s.DialContext(context.Background(), "tcp", "host.ts.net:80")
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if len(fake.dials) != 1 || fake.dials[0] != "tcp host.ts.net:80" {
		t.Fatalf("dials = %v", fake.dials)
	}
	if err := s.Close(); err != nil || !fake.closed || s.Status().State != StateStopped {
		t.Fatalf("close: err=%v closed=%v status=%+v", err, fake.closed, s.Status())
	}
	if err := s.Close(); err != nil {
		t.Fatalf("idempotent close: %v", err)
	}
}

func TestLifecycleFailuresAreVisible(t *testing.T) {
	want := errors.New("login failed")
	fake := &fakeServer{upErr: want}
	s, err := New(Config{Hostname: "client", StateDir: t.TempDir(), Logger: log.New(io.Discard, "", 0)})
	if err != nil {
		t.Fatal(err)
	}
	s.newServer = func(Config, func(string, ...any)) embeddedServer { return fake }
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background()); err == nil {
		t.Fatal("duplicate Start unexpectedly succeeded")
	}
	if err := s.WaitReady(context.Background()); !errors.Is(err, want) {
		t.Fatalf("WaitReady error = %v", err)
	}
	if got := s.Status(); got.State != StateDegraded || got.LastError != want.Error() {
		t.Fatalf("failed status = %+v", got)
	}
	_ = s.Close()
}
