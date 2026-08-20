// Package transport connects the client protocol to a Codex Remote Host.
package transport

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/coder/websocket"
)

const (
	// Subprotocol is the only WebSocket subprotocol supported by protocol v1.
	Subprotocol = "codex-remote.v1.protojson"
	defaultPort = "80"
	connectPath = "/connect"
	// DefaultReadLimit is deliberately above the Host's current advertised
	// frame limit. The protocol layer still enforces ServerHello.max_frame_bytes.
	DefaultReadLimit int64 = 8 << 20
)

// DialContextFunc matches net.Dialer's and tsnet.Server's dial signature.
type DialContextFunc func(context.Context, string, string) (net.Conn, error)

// Connection is the minimal full-duplex WebSocket contract used by the client
// protocol. Production implementations are returned by Dial; tests may fake it.
type Connection interface {
	Read(context.Context) (websocket.MessageType, []byte, error)
	Write(context.Context, websocket.MessageType, []byte) error
	Close(websocket.StatusCode, string) error
}

// Config selects exactly one route: embedded Tailnet by default, or an
// explicitly enabled loopback-only direct connection for tests and local
// development.
type Config struct {
	// Endpoint accepts a Tailnet DNS name/IP or a complete ws URL. Missing port
	// and path become :80 and /connect.
	Endpoint string
	// DialContext must be Service.DialContext in production.
	DialContext DialContextFunc
	// DirectLoopback bypasses Tailnet only when Endpoint resolves syntactically
	// to localhost or a loopback IP. It is never an automatic fallback.
	DirectLoopback bool
	ReadLimit      int64
	HTTPHeader     http.Header
}

// DialError retains an HTTP status when the WebSocket upgrade reached a Host
// but failed, while still supporting errors.Is/errors.As through Unwrap.
type DialError struct {
	Endpoint   string
	StatusCode int
	Err        error
}

func (e *DialError) Error() string {
	if e.StatusCode != 0 {
		return fmt.Sprintf("dial %s: WebSocket upgrade returned HTTP %d: %v", e.Endpoint, e.StatusCode, e.Err)
	}
	return fmt.Sprintf("dial %s: %v", e.Endpoint, e.Err)
}

func (e *DialError) Unwrap() error { return e.Err }

// Dial opens the protocol WebSocket. In production the HTTP transport's TCP
// dial is supplied by embedded tsnet, so the outer URL remains plain ws while
// being reachable only through the Tailnet data plane.
func Dial(ctx context.Context, cfg Config) (Connection, error) {
	endpoint, err := NormalizeEndpoint(cfg.Endpoint, cfg.DirectLoopback)
	if err != nil {
		return nil, err
	}

	var httpClient *http.Client
	if cfg.DirectLoopback {
		if cfg.DialContext != nil {
			return nil, errors.New("direct loopback transport cannot also specify a Tailnet dialer")
		}
	} else {
		if cfg.DialContext == nil {
			return nil, errors.New("embedded Tailnet DialContext is required outside explicit direct loopback mode")
		}
		httpClient = &http.Client{Transport: &http.Transport{
			DialContext:       cfg.DialContext,
			ForceAttemptHTTP2: false,
			Proxy:             nil,
		}}
	}

	conn, response, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{
		HTTPClient:      httpClient,
		HTTPHeader:      cfg.HTTPHeader.Clone(),
		Subprotocols:    []string{Subprotocol},
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		status := 0
		if response != nil {
			status = response.StatusCode
			if response.Body != nil {
				_ = response.Body.Close()
			}
		}
		return nil, &DialError{Endpoint: endpoint, StatusCode: status, Err: err}
	}
	if got := conn.Subprotocol(); got != Subprotocol {
		_ = conn.Close(websocket.StatusProtocolError, "required subprotocol was not negotiated")
		return nil, fmt.Errorf("Host negotiated WebSocket subprotocol %q, want %q", got, Subprotocol)
	}
	limit := cfg.ReadLimit
	if limit <= 0 {
		limit = DefaultReadLimit
	}
	conn.SetReadLimit(limit)
	return conn, nil
}

// NormalizeEndpoint makes the production contract explicit and rejects
// accidental host-network exposure in direct mode.
func NormalizeEndpoint(raw string, directLoopback bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("Host endpoint is required")
	}
	if !strings.Contains(raw, "://") {
		if ip := net.ParseIP(raw); ip != nil && strings.Contains(raw, ":") {
			raw = "[" + raw + "]"
		}
		raw = "ws://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("parse Host endpoint: %w", err)
	}
	if u.Scheme != "ws" {
		return "", fmt.Errorf("Host endpoint scheme must be plain ws, got %q", u.Scheme)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("Host endpoint must not contain credentials, query, or fragment")
	}
	if u.Hostname() == "" {
		return "", errors.New("Host endpoint hostname is required")
	}
	if u.Port() == "" {
		u.Host = net.JoinHostPort(u.Hostname(), defaultPort)
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = connectPath
	}
	if u.Path != connectPath {
		return "", fmt.Errorf("Host endpoint path must be %s", connectPath)
	}

	if directLoopback {
		if !isLoopbackHost(u.Hostname()) {
			return "", fmt.Errorf("direct development transport is restricted to loopback, got %q", u.Hostname())
		}
	} else if u.Port() != defaultPort {
		return "", fmt.Errorf("Tailnet Host endpoint port must be %s, got %q", defaultPort, u.Port())
	}
	return u.String(), nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
