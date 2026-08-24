package tailnet

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"tailscale.com/feature/buildfeatures"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/net/netmon"
	"tailscale.com/net/netns"
	"tailscale.com/net/tshttpproxy"
	"tailscale.com/types/logger"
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
	if !nativeProxySupportOmitted {
		if err == nil || !strings.Contains(err.Error(), "run make build") {
			t.Fatalf("untagged New error = %v; want repository-build guidance", err)
		}
		return
	}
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
	requireNativeDirectBuild(t)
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
	requireNativeDirectBuild(t)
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

func TestUntaggedNativeServiceFailsClosed(t *testing.T) {
	if nativeProxySupportOmitted {
		t.Skip("production proxy-omission build is expected to start")
	}
	_, err := New(Config{Hostname: "client", StateDir: t.TempDir(), Logger: log.New(io.Discard, "", 0)})
	if err == nil || !strings.Contains(err.Error(), "run make build") {
		t.Fatalf("New error = %v; want fail-closed repository-build guidance", err)
	}
}

const proxyPolicyHelperEnv = "CODEX_REMOTE_PROXY_POLICY_HELPER"

func TestNativeProxyEnvironmentIsIgnored(t *testing.T) {
	if !nativeProxySupportOmitted {
		t.Skip("production proxy policy is tested in the tagged test pass")
	}
	if os.Getenv(proxyPolicyHelperEnv) == "1" {
		runProxyPolicyHelper(t)
		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestNativeProxyEnvironmentIsIgnored$")
	cmd.Env = proxyHelperEnvironment(os.Environ())
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("proxy policy subprocess: %v\n%s", err, output)
	}
}

func runProxyPolicyHelper(t *testing.T) {
	t.Helper()
	if buildfeatures.HasUseProxy {
		t.Fatal("production test binary unexpectedly includes Tailscale proxy support")
	}
	for name, want := range map[string]string{
		"HTTP_PROXY":  "http://127.0.0.1:18080",
		"http_proxy":  "http://127.0.0.1:18080",
		"HTTPS_PROXY": "http://127.0.0.1:18443",
		"https_proxy": "http://127.0.0.1:18443",
		"ALL_PROXY":   "socks5://127.0.0.1:11080",
		"all_proxy":   "socks5://127.0.0.1:11080",
	} {
		if got := os.Getenv(name); got != want {
			t.Fatalf("%s = %q; want unchanged %q", name, got, want)
		}
	}
	if _, err := New(Config{Hostname: "client", StateDir: t.TempDir(), Logger: log.New(io.Discard, "", 0)}); err != nil {
		t.Fatalf("install direct proxy policy: %v", err)
	}
	for _, rawURL := range []string{"http://control.example.test/", "https://control.example.test/"} {
		req, err := http.NewRequest(http.MethodGet, rawURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		standardProxy, err := http.ProxyFromEnvironment(req)
		if err != nil || standardProxy == nil {
			t.Fatalf("standard ProxyFromEnvironment(%s) = %v, %v; proxy environment is not active", rawURL, standardProxy, err)
		}
		proxy, err := tshttpproxy.ProxyFromEnvironment(req)
		if err != nil || proxy != nil {
			t.Fatalf("Tailscale ProxyFromEnvironment(%s) = %v, %v; want direct", rawURL, proxy, err)
		}
	}
	if dialer := netns.NewDialer(logger.Discard, netmon.NewStatic()); netns.IsSOCKSDialer(dialer) {
		t.Fatal("Tailscale netns dialer unexpectedly uses ALL_PROXY SOCKS wrapper")
	}
}

func proxyHelperEnvironment(current []string) []string {
	drop := map[string]bool{
		"HTTP_PROXY": true, "http_proxy": true,
		"HTTPS_PROXY": true, "https_proxy": true,
		"ALL_PROXY": true, "all_proxy": true,
		"NO_PROXY": true, "no_proxy": true,
		"REQUEST_METHOD":     true,
		proxyPolicyHelperEnv: true,
	}
	env := make([]string, 0, len(current)+7)
	for _, entry := range current {
		name, _, _ := strings.Cut(entry, "=")
		if !drop[name] {
			env = append(env, entry)
		}
	}
	return append(env,
		proxyPolicyHelperEnv+"=1",
		"HTTP_PROXY=http://127.0.0.1:18080",
		"http_proxy=http://127.0.0.1:18080",
		"HTTPS_PROXY=http://127.0.0.1:18443",
		"https_proxy=http://127.0.0.1:18443",
		"ALL_PROXY=socks5://127.0.0.1:11080",
		"all_proxy=socks5://127.0.0.1:11080",
	)
}

func requireNativeDirectBuild(t *testing.T) {
	t.Helper()
	if !nativeProxySupportOmitted {
		t.Skip("lifecycle runs in the production-tagged test pass")
	}
}
