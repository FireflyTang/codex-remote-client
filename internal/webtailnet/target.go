// Package webtailnet contains transport-neutral pieces of the browser Tailnet
// bridge. The userspace Tailscale engine itself lives in the js/wasm command.
package webtailnet

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

const Subprotocol = "codex-remote.v1.protojson"

type Target struct {
	URL     string
	Address string
}

// ParseTarget accepts only the plain WebSocket endpoint carried inside the
// encrypted Tailnet. UserDial, rather than a browser WebSocket, reaches Address.
func ParseTarget(raw string) (Target, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return Target{}, fmt.Errorf("parse Host URL: %w", err)
	}
	if u.Scheme != "ws" {
		return Target{}, fmt.Errorf("Host URL scheme must be ws")
	}
	if u.User != nil || u.Fragment != "" || u.Hostname() == "" {
		return Target{}, fmt.Errorf("Host URL must contain only a host, optional port, path, and query")
	}
	port := u.Port()
	if port == "" {
		port = "80"
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = "/connect"
	}
	if !strings.HasPrefix(u.Path, "/") {
		return Target{}, fmt.Errorf("Host URL path must be absolute")
	}
	return Target{URL: u.String(), Address: net.JoinHostPort(u.Hostname(), port)}, nil
}
