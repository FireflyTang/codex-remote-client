package transport

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestNormalizeEndpoint(t *testing.T) {
	tests := []struct {
		name   string
		raw    string
		direct bool
		want   string
		bad    bool
	}{
		{name: "tailnet DNS", raw: "host.tailnet-name.ts.net", want: "ws://host.tailnet-name.ts.net:80/connect"},
		{name: "tailnet IPv6", raw: "fd7a:115c:a1e0::1", want: "ws://[fd7a:115c:a1e0::1]:80/connect"},
		{name: "complete", raw: "ws://host:80/connect", want: "ws://host:80/connect"},
		{name: "loopback", raw: "ws://127.0.0.1:9080/connect", direct: true, want: "ws://127.0.0.1:9080/connect"},
		{name: "loopback localhost", raw: "localhost:9080", direct: true, want: "ws://localhost:9080/connect"},
		{name: "wss", raw: "wss://host/connect", bad: true},
		{name: "production alternate port", raw: "ws://host:9080/connect", bad: true},
		{name: "direct remote", raw: "ws://192.168.1.2:9080/connect", direct: true, bad: true},
		{name: "wrong path", raw: "ws://host:80/rpc", bad: true},
		{name: "query", raw: "ws://host:80/connect?x=1", bad: true},
		{name: "empty", bad: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeEndpoint(tc.raw, tc.direct)
			if tc.bad {
				if err == nil {
					t.Fatalf("NormalizeEndpoint() = %q, want error", got)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("NormalizeEndpoint() = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestDirectLoopbackDialAndTextRoundTrip(t *testing.T) {
	server := echoServer(t)
	defer server.Close()
	endpoint := "ws" + strings.TrimPrefix(server.URL, "http") + "/connect"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := Dial(ctx, Config{Endpoint: endpoint, DirectLoopback: true})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"ping":true}`)); err != nil {
		t.Fatal(err)
	}
	typ, payload, err := conn.Read(ctx)
	if err != nil || typ != websocket.MessageText || string(payload) != `{"ping":true}` {
		t.Fatalf("read = %v %q %v", typ, payload, err)
	}
}

func TestProductionUsesProvidedTailnetDialer(t *testing.T) {
	server := echoServer(t)
	defer server.Close()
	actual := strings.TrimPrefix(server.URL, "http://")
	var calls atomic.Int32
	dialer := func(ctx context.Context, network, address string) (net.Conn, error) {
		calls.Add(1)
		if network != "tcp" || address != "host.tailnet:80" {
			t.Fatalf("Tailnet dial = %s %s", network, address)
		}
		var d net.Dialer
		return d.DialContext(ctx, "tcp", actual)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := Dial(ctx, Config{Endpoint: "host.tailnet", DialContext: dialer})
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "done")
	if calls.Load() != 1 {
		t.Fatalf("Tailnet dial calls = %d", calls.Load())
	}
}

func TestRoutesAreStrictlySeparated(t *testing.T) {
	if _, err := Dial(context.Background(), Config{Endpoint: "host.tailnet"}); err == nil || !strings.Contains(err.Error(), "Tailnet") {
		t.Fatalf("production without Tailnet dialer error = %v", err)
	}
	stub := func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("unused") }
	if _, err := Dial(context.Background(), Config{Endpoint: "localhost:1", DirectLoopback: true, DialContext: stub}); err == nil {
		t.Fatal("mixed direct and Tailnet route unexpectedly accepted")
	}
}

func TestUpgradeFailurePreservesHTTPStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no", http.StatusForbidden)
	}))
	defer server.Close()
	endpoint := "ws" + strings.TrimPrefix(server.URL, "http") + "/connect"
	_, err := Dial(context.Background(), Config{Endpoint: endpoint, DirectLoopback: true})
	var dialErr *DialError
	if !errors.As(err, &dialErr) || dialErr.StatusCode != http.StatusForbidden {
		t.Fatalf("Dial error = %#v", err)
	}
}

func echoServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != connectPath {
			http.NotFound(w, r)
			return
		}
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{Subprotocol}})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			typ, payload, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			if err := conn.Write(r.Context(), typ, payload); err != nil {
				return
			}
		}
	}))
}
