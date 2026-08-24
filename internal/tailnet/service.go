// Package tailnet owns the embedded Tailscale node used by the Linux client.
package tailnet

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tsnet"
)

// State is the client node's coarse lifecycle state.
type State string

const (
	StateStopped      State = "stopped"
	StateStarting     State = "starting"
	StateAuthRequired State = "auth_required"
	StateConnecting   State = "connecting"
	StateReady        State = "ready"
	StateDegraded     State = "degraded"
	StateStopping     State = "stopping"
)

// Config configures the application-private tsnet node. It never discovers or
// controls a system tailscaled.
type Config struct {
	Hostname  string
	StateDir  string
	AuthKey   string
	Verbose   bool
	Logger    *log.Logger
	OnAuthURL func(string)
}

// Status is a snapshot and may be read concurrently with the lifecycle calls.
type Status struct {
	State      State
	Hostname   string
	StateDir   string
	AuthURL    string
	TailnetIPs []netip.Addr
	LastError  string
}

type embeddedServer interface {
	Start() error
	Up(context.Context) (*ipnstate.Status, error)
	Dial(context.Context, string, string) (net.Conn, error)
	Close() error
}

// Service exposes a net.Dialer-compatible function backed only by tsnet.
type Service struct {
	cfg Config

	mu      sync.RWMutex
	state   State
	authURL string
	lastErr error
	status  *ipnstate.Status
	server  embeddedServer

	newServer func(Config, func(string, ...any)) embeddedServer
}

var authURLPattern = regexp.MustCompile(`https://login\.tailscale\.com/[^\s]+`)

// New validates config without starting network activity.
func New(cfg Config) (*Service, error) {
	if strings.TrimSpace(cfg.Hostname) == "" {
		return nil, errors.New("tailnet hostname is required")
	}
	if strings.TrimSpace(cfg.StateDir) == "" {
		return nil, errors.New("tailnet state directory is required")
	}
	if err := installDirectProxyPolicy(); err != nil {
		return nil, err
	}
	if cfg.Logger == nil {
		cfg.Logger = log.New(os.Stderr, "tailnet: ", log.LstdFlags)
	}
	s := &Service{cfg: cfg, state: StateStopped}
	s.newServer = func(cfg Config, logf func(string, ...any)) embeddedServer {
		server := &tsnet.Server{
			Hostname: cfg.Hostname,
			Dir:      filepath.Clean(cfg.StateDir),
			AuthKey:  cfg.AuthKey,
			Logf:     logf,
		}
		return server
	}
	return s, nil
}

// Start initializes the embedded node. WaitReady completes interactive login
// and must succeed before DialContext is used.
func (s *Service) Start(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.state != StateStopped {
		state := s.state
		s.mu.Unlock()
		return fmt.Errorf("tailnet cannot start from %s", state)
	}
	s.state = StateStarting
	s.lastErr = nil
	s.mu.Unlock()

	if err := os.MkdirAll(s.cfg.StateDir, 0o700); err != nil {
		return s.fail(err)
	}
	if err := os.Chmod(s.cfg.StateDir, 0o700); err != nil {
		return s.fail(err)
	}

	server := s.newServer(s.cfg, func(format string, args ...any) {
		message := fmt.Sprintf(format, args...)
		if s.cfg.Verbose {
			s.cfg.Logger.Printf("%s", message)
		}
		if u := authURLPattern.FindString(message); u != "" {
			s.setAuthURL(u)
		}
	})
	s.mu.Lock()
	s.server = server
	// The server factory/log hook may already have reported an interactive
	// authentication URL. Do not overwrite that observable state.
	if s.state != StateAuthRequired {
		s.state = StateConnecting
	}
	s.mu.Unlock()
	if err := server.Start(); err != nil {
		return s.fail(err)
	}
	return nil
}

// WaitReady waits for authentication and Tailnet readiness. During an
// interactive login, OnAuthURL and Logger receive the browser URL.
func (s *Service) WaitReady(ctx context.Context) error {
	s.mu.RLock()
	server := s.server
	s.mu.RUnlock()
	if server == nil {
		return errors.New("tailnet is not started")
	}
	status, err := server.Up(ctx)
	if err != nil {
		return s.fail(err)
	}
	s.mu.Lock()
	s.status = status
	s.state = StateReady
	s.authURL = ""
	s.lastErr = nil
	s.mu.Unlock()
	return nil
}

// StartAndWait is the usual CLI lifecycle entrypoint.
func (s *Service) StartAndWait(ctx context.Context) error {
	if err := s.Start(ctx); err != nil {
		return err
	}
	return s.WaitReady(ctx)
}

// DialContext implements the signature expected by http.Transport. All
// traffic is routed through this Service's embedded Tailnet node.
func (s *Service) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	s.mu.RLock()
	server, state := s.server, s.state
	s.mu.RUnlock()
	if server == nil || state != StateReady {
		return nil, fmt.Errorf("tailnet is not ready: %s", state)
	}
	conn, err := server.Dial(ctx, network, address)
	if err != nil {
		s.mu.Lock()
		s.lastErr = err
		s.mu.Unlock()
		return nil, err
	}
	return conn, nil
}

// Status returns the current lifecycle and the IPs allocated to this client
// node. AuthURL is populated only while interactive authentication is pending.
func (s *Service) Status() Status {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := Status{State: s.state, Hostname: s.cfg.Hostname, StateDir: s.cfg.StateDir, AuthURL: s.authURL}
	if s.status != nil {
		out.TailnetIPs = append(out.TailnetIPs, s.status.TailscaleIPs...)
	}
	if s.lastErr != nil {
		out.LastError = s.lastErr.Error()
	}
	return out
}

// Close stops only the embedded node. It does not affect system Tailscale.
func (s *Service) Close() error {
	s.mu.Lock()
	if s.state == StateStopped {
		s.mu.Unlock()
		return nil
	}
	s.state = StateStopping
	server := s.server
	s.mu.Unlock()

	var err error
	if server != nil {
		err = server.Close()
	}
	s.mu.Lock()
	s.state = StateStopped
	s.server = nil
	s.status = nil
	s.authURL = ""
	if err != nil {
		s.lastErr = err
	}
	s.mu.Unlock()
	return err
}

func (s *Service) setAuthURL(url string) {
	s.mu.Lock()
	changed := s.authURL != url
	s.authURL = url
	s.state = StateAuthRequired
	s.mu.Unlock()
	if !changed {
		return
	}
	s.cfg.Logger.Printf("authentication required: %s", url)
	if s.cfg.OnAuthURL != nil {
		s.cfg.OnAuthURL(url)
	}
}

func (s *Service) fail(err error) error {
	s.mu.Lock()
	s.state = StateDegraded
	s.lastErr = err
	s.mu.Unlock()
	return err
}

// DefaultHostname provides a stable name when StateDir is reused.
func DefaultHostname() string {
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		return "codex-remote-client"
	}
	host = strings.ToLower(host)
	host = regexp.MustCompile(`[^a-z0-9-]+`).ReplaceAllString(host, "-")
	host = strings.Trim(host, "-")
	if host == "" {
		return "codex-remote-client"
	}
	return "codex-remote-client-" + host
}

// DefaultStateDir uses the per-user config directory so the tsnet identity is
// preserved across normal client restarts.
func DefaultStateDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "codex-remote-client", "tsnet"), nil
}
