//go:build js && wasm

// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

// This command is a Codex Remote-specific derivative of
// tailscale.com/cmd/tsconnect/wasm. It keeps the official userspace engine,
// netstack, ephemeral interactive login, and browser-backed state store, then
// adds one RFC6455 connection carried by tsdial.Dialer.UserDial.
package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"syscall/js"
	"time"

	"github.com/FireflyTang/codex-remote-client/internal/webtailnet"
	"github.com/gorilla/websocket"
	"tailscale.com/control/controlclient"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnauth"
	"tailscale.com/ipn/ipnlocal"
	"tailscale.com/ipn/store/mem"
	"tailscale.com/logpolicy"
	"tailscale.com/logtail"
	"tailscale.com/net/netns"
	"tailscale.com/net/tsdial"
	"tailscale.com/tailcfg"
	"tailscale.com/tsd"
	"tailscale.com/types/views"
	"tailscale.com/wgengine"
	"tailscale.com/wgengine/netstack"
	"tailscale.com/words"
)

var controlURL = ipn.DefaultControlURL

func main() {
	js.Global().Set("newCodexRemoteTailnet", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) != 1 {
			return jsError("newCodexRemoteTailnet(config) requires one argument")
		}
		bridge, err := newBridge(args[0])
		if err != nil {
			return jsError(err.Error())
		}
		return bridge.jsAPI()
	}))
	select {}
}

type bridge struct {
	dialer     *tsdial.Dialer
	lb         *ipnlocal.LocalBackend
	controlURL string
	authKey    string
	hostname   string

	mu        sync.Mutex
	writeMu   sync.Mutex
	callbacks js.Value
	conn      *websocket.Conn
	cancel    context.CancelFunc
}

func newBridge(config js.Value) (*bridge, error) {
	netns.SetEnabled(false)
	var store ipn.StateStore = new(mem.Store)
	if value := config.Get("stateStorage"); !value.IsUndefined() && !value.IsNull() {
		store = &jsStateStore{value: value}
	}
	curl := controlURL
	if value := config.Get("controlURL"); value.Type() == js.TypeString {
		curl = value.String()
	}
	authKey := ""
	if value := config.Get("authKey"); value.Type() == js.TypeString {
		authKey = value.String()
	}
	hostname := generateHostname()
	if value := config.Get("hostname"); value.Type() == js.TypeString && value.String() != "" {
		hostname = value.String()
	}

	lpc := getOrCreateLogPolicyConfig(store)
	logger := logtail.NewLogger(logtail.Config{
		Collection: lpc.Collection, PrivateID: lpc.PrivateID, CompressLogs: false,
		HTTPC: &http.Client{Transport: &noCORSTransport{http.DefaultTransport}},
	}, log.Printf)
	logf := logger.Logf
	sys := tsd.NewSystem()
	sys.Set(store)
	dialer := &tsdial.Dialer{Logf: logf}
	dialer.SetBus(sys.Bus.Get())
	engine, err := wgengine.NewUserspaceEngine(logf, wgengine.Config{
		Dialer: dialer, SetSubsystem: sys.Set, ControlKnobs: sys.ControlKnobs(),
		HealthTracker: sys.HealthTracker.Get(), ExtraRootCAs: sys.ExtraRootCAs,
		Metrics: sys.UserMetricsRegistry(), EventBus: sys.Bus.Get(),
	})
	if err != nil {
		return nil, fmt.Errorf("create userspace engine: %w", err)
	}
	sys.Set(engine)
	ns, err := netstack.Create(logf, sys.Tun.Get(), engine, sys.MagicSock.Get(), dialer, sys.DNSManager.Get(), sys.ProxyMapper())
	if err != nil {
		return nil, fmt.Errorf("create netstack: %w", err)
	}
	sys.Set(ns)
	ns.ProcessLocalIPs, ns.ProcessSubnets = true, true
	dialer.UseNetstackForIP = func(netip.Addr) bool { return true }
	dialer.NetstackDialTCP = func(ctx context.Context, dst netip.AddrPort) (net.Conn, error) { return ns.DialContextTCP(ctx, dst) }
	dialer.NetstackDialUDP = func(ctx context.Context, dst netip.AddrPort) (net.Conn, error) { return ns.DialContextUDP(ctx, dst) }
	sys.NetstackRouter.Set(true)
	sys.Tun.Get().Start()
	lb, err := ipnlocal.NewLocalBackend(logf, lpc.PublicID, sys, controlclient.LoginEphemeral)
	if err != nil {
		return nil, fmt.Errorf("create LocalBackend: %w", err)
	}
	if err := ns.Start(lb); err != nil {
		return nil, fmt.Errorf("start netstack: %w", err)
	}
	return &bridge{dialer: dialer, lb: lb, controlURL: curl, authKey: authKey, hostname: hostname}, nil
}

func (b *bridge) jsAPI() map[string]any {
	return map[string]any{
		"run": js.FuncOf(func(_ js.Value, args []js.Value) any {
			if len(args) != 1 {
				return jsError("run(callbacks) requires one argument")
			}
			b.run(args[0])
			return nil
		}),
		"login": js.FuncOf(func(_ js.Value, _ []js.Value) any { go b.lb.StartLoginInteractive(context.Background()); return nil }),
		"logout": js.FuncOf(func(_ js.Value, _ []js.Value) any {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = b.lb.Logout(ctx, ipnauth.Self)
			}()
			return nil
		}),
		"connect": js.FuncOf(func(_ js.Value, args []js.Value) any {
			if len(args) != 1 || args[0].Type() != js.TypeString {
				return rejectedPromise("connect(url) requires one string")
			}
			return makePromise(func() (any, error) { return nil, b.connect(args[0].String()) })
		}),
		"send": js.FuncOf(func(_ js.Value, args []js.Value) any {
			if len(args) != 1 || args[0].Type() != js.TypeString {
				return rejectedPromise("send(text) requires one string")
			}
			text := args[0].String()
			return makePromise(func() (any, error) { return nil, b.send(text) })
		}),
		"close": js.FuncOf(func(_ js.Value, _ []js.Value) any { b.close("client closed"); return nil }),
	}
}

var stateNames = map[ipn.State]string{
	ipn.NoState: "NoState", ipn.InUseOtherUser: "InUseOtherUser", ipn.NeedsLogin: "NeedsLogin",
	ipn.NeedsMachineAuth: "NeedsMachineAuth", ipn.Stopped: "Stopped", ipn.Starting: "Starting", ipn.Running: "Running",
}

func (b *bridge) run(callbacks js.Value) {
	b.mu.Lock()
	b.callbacks = callbacks
	b.mu.Unlock()
	b.callback("notifyState", "NoState")
	b.lb.SetNotifyCallback(func(n ipn.Notify) {
		defer func() {
			if recovered := recover(); recovered != nil {
				b.callback("notifyPanicRecover", fmt.Sprint(recovered))
			}
		}()
		if n.State != nil {
			b.callback("notifyState", stateNames[*n.State])
		}
		if n.BrowseToURL != nil {
			b.callback("notifyBrowseToURL", *n.BrowseToURL)
		}
		if n.SelfChange != nil || n.NetMap != nil || len(n.PeersChanged) > 0 || len(n.PeersRemoved) > 0 || len(n.PeerChangedPatch) > 0 {
			if snapshot, err := json.Marshal(buildNetMap(b.lb)); err == nil {
				b.callback("notifyNetMap", string(snapshot))
			}
			b.logNetMapSummary()
		}
	})
	go func() {
		if err := b.lb.Start(ipn.Options{UpdatePrefs: &ipn.Prefs{
			ControlURL: b.controlURL, RouteAll: false, WantRunning: true, Hostname: b.hostname,
		}, AuthKey: b.authKey}); err != nil {
			b.callback("notifyPanicRecover", "Tailscale start: "+err.Error())
		}
	}()
}

func (b *bridge) connect(rawURL string) error {
	target, err := webtailnet.ParseTarget(rawURL)
	if err != nil {
		return err
	}
	b.logNetMapSummary()
	b.diagnostic("connect target resolved url=%s address=%s", diagnosticURL(target.URL), target.Address)
	b.close("replaced")
	b.callback("notifySocketState", "connecting", target.Address)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	upgradeStarted := time.Now()
	dialer := websocket.Dialer{
		NetDialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			started := time.Now()
			b.diagnostic("Tailnet TCP dial start address=%s", target.Address)
			conn, err := b.dialer.UserDial(ctx, "tcp", target.Address)
			elapsed := time.Since(started)
			if err != nil {
				dialErr := &tailnetTCPDialError{address: target.Address, elapsed: elapsed, err: err}
				b.diagnostic("%v", dialErr)
				return nil, dialErr
			}
			b.diagnostic("Tailnet TCP dial succeeded address=%s elapsed=%s", target.Address, elapsed.Round(time.Millisecond))
			return conn, nil
		},
		Subprotocols: []string{webtailnet.Subprotocol},
	}
	b.diagnostic("Host WebSocket upgrade start url=%s", diagnosticURL(target.URL))
	conn, response, err := dialer.DialContext(ctx, target.URL, nil)
	cancel()
	upgradeElapsed := time.Since(upgradeStarted).Round(time.Millisecond)
	if err != nil {
		status := "no HTTP response"
		if response != nil {
			status = response.Status
		}
		b.diagnostic("Host WebSocket upgrade failed status=%s elapsed=%s error=%v", status, upgradeElapsed, err)
		var tcpErr *tailnetTCPDialError
		if errors.As(err, &tcpErr) {
			return tcpErr
		}
		if response != nil {
			return fmt.Errorf("Host WebSocket upgrade failed with HTTP status %s after %s: %w", response.Status, upgradeElapsed, err)
		}
		return fmt.Errorf("Host WebSocket upgrade failed before HTTP response after %s: %w", upgradeElapsed, err)
	}
	if conn.Subprotocol() != webtailnet.Subprotocol {
		_ = conn.Close()
		err := fmt.Errorf("Host selected WebSocket subprotocol %q, require %q", conn.Subprotocol(), webtailnet.Subprotocol)
		b.diagnostic("Host WebSocket upgrade failed status=%s elapsed=%s error=%v", responseStatus(response), upgradeElapsed, err)
		return fmt.Errorf("Host WebSocket upgrade failed after %s: %w", upgradeElapsed, err)
	}
	b.diagnostic("Host WebSocket upgrade succeeded status=%s elapsed=%s", responseStatus(response), upgradeElapsed)
	ctx, cancel = context.WithCancel(context.Background())
	b.mu.Lock()
	b.conn, b.cancel = conn, cancel
	b.mu.Unlock()
	b.callback("notifySocketState", "open", target.Address)
	b.diagnostic("Host socket open address=%s subprotocol=%s", target.Address, conn.Subprotocol())
	go b.readLoop(ctx, conn)
	return nil
}

func (b *bridge) readLoop(ctx context.Context, conn *websocket.Conn) {
	b.diagnostic("Host socket read loop started")
	for {
		messageType, data, err := conn.ReadMessage()
		if err != nil {
			select {
			case <-ctx.Done():
				b.diagnostic("Host socket read loop closed by client")
				return
			default:
			}
			detail := "Host WebSocket read failed: " + err.Error()
			b.diagnostic("%s", detail)
			b.finishConn(conn, "error", detail)
			return
		}
		if messageType != websocket.TextMessage {
			detail := "Host WebSocket read failed: Host sent a binary WebSocket message"
			b.diagnostic("%s", detail)
			b.finishConn(conn, "error", detail)
			return
		}
		b.callback("notifyMessage", string(data))
	}
}

func (b *bridge) send(text string) error {
	b.mu.Lock()
	conn := b.conn
	b.mu.Unlock()
	if conn == nil {
		return fmt.Errorf("Host socket is not open")
	}
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	if err := conn.WriteMessage(websocket.TextMessage, []byte(text)); err != nil {
		detail := "Host WebSocket write failed: " + err.Error()
		b.diagnostic("%s", detail)
		b.finishConn(conn, "error", detail)
		return errors.New(detail)
	}
	return nil
}

func (b *bridge) close(reason string) {
	b.mu.Lock()
	conn, cancel := b.conn, b.cancel
	b.conn, b.cancel = nil, nil
	b.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if conn != nil {
		b.writeMu.Lock()
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, reason), time.Now().Add(time.Second))
		b.writeMu.Unlock()
		_ = conn.Close()
		b.callback("notifySocketState", "closed", reason)
		b.diagnostic("Host socket closed by client")
	}
}

func (b *bridge) finishConn(conn *websocket.Conn, state, detail string) {
	b.mu.Lock()
	if b.conn != conn {
		b.mu.Unlock()
		return
	}
	b.conn, b.cancel = nil, nil
	b.mu.Unlock()
	_ = conn.Close()
	b.callback("notifySocketState", state, detail)
}

type tailnetTCPDialError struct {
	address string
	elapsed time.Duration
	err     error
}

func (e *tailnetTCPDialError) Error() string {
	return fmt.Sprintf("Tailnet TCP dial failed address=%s elapsed=%s: %v", e.address, e.elapsed.Round(time.Millisecond), e.err)
}

func (e *tailnetTCPDialError) Unwrap() error { return e.err }

func (b *bridge) diagnostic(format string, args ...any) {
	b.callback("notifyDiagnostic", fmt.Sprintf(format, args...))
}

func (b *bridge) logNetMapSummary() {
	if summary, err := json.Marshal(buildNetMapSummary(b.lb)); err == nil {
		b.diagnostic("netmap %s", summary)
	}
}

func diagnosticURL(rawURL string) string {
	for i, char := range rawURL {
		if char == '?' {
			return rawURL[:i] + "?<omitted>"
		}
	}
	return rawURL
}

func responseStatus(response *http.Response) string {
	if response == nil {
		return "no HTTP response"
	}
	return response.Status
}

func (b *bridge) callback(name string, args ...any) {
	b.mu.Lock()
	callbacks := b.callbacks
	b.mu.Unlock()
	if callbacks.IsUndefined() || callbacks.IsNull() {
		return
	}
	fn := callbacks.Get(name)
	if fn.Type() != js.TypeFunction {
		return
	}
	fn.Invoke(args...)
}

type jsStateStore struct{ value js.Value }

func (s *jsStateStore) ReadState(id ipn.StateKey) ([]byte, error) {
	v := s.value.Call("getState", string(id))
	if v.IsNull() || v.IsUndefined() || v.String() == "" {
		return nil, ipn.ErrStateNotExist
	}
	return hex.DecodeString(v.String())
}
func (s *jsStateStore) WriteState(id ipn.StateKey, data []byte) error {
	s.value.Call("setState", string(id), hex.EncodeToString(data))
	return nil
}

type netMap struct {
	Self      netMapSelf   `json:"self"`
	Peers     []netMapPeer `json:"peers"`
	LockedOut bool         `json:"lockedOut"`
}
type netMapNode struct {
	Name       string   `json:"name"`
	Addresses  []string `json:"addresses"`
	NodeKey    string   `json:"nodeKey"`
	MachineKey string   `json:"machineKey"`
}
type netMapSelf struct {
	netMapNode
	MachineStatus string `json:"machineStatus"`
}
type netMapPeer struct {
	netMapNode
	Online *bool `json:"online,omitempty"`
}

type netMapNodeSummary struct {
	Name      string   `json:"name"`
	Addresses []string `json:"addresses"`
	Online    *bool    `json:"online,omitempty"`
}

type netMapSummary struct {
	Self  netMapNodeSummary   `json:"self"`
	Peers []netMapNodeSummary `json:"peers"`
}

func buildNetMap(lb *ipnlocal.LocalBackend) netMap {
	nm := lb.NetMapWithPeers()
	if nm == nil {
		return netMap{}
	}
	status := map[tailcfg.MachineStatus]string{tailcfg.MachineUnknown: "MachineUnknown", tailcfg.MachineUnauthorized: "MachineUnauthorized", tailcfg.MachineAuthorized: "MachineAuthorized", tailcfg.MachineInvalid: "MachineInvalid"}
	result := netMap{Self: netMapSelf{netMapNode: netMapNode{Name: nm.SelfName(), Addresses: mapSliceView(nm.GetAddresses(), func(a netip.Prefix) string { return a.Addr().String() }), NodeKey: nm.NodeKey.String(), MachineKey: nm.MachineKey.String()}, MachineStatus: status[nm.GetMachineStatus()]}, LockedOut: nm.TKAEnabled && nm.SelfNode.KeySignature().Len() == 0}
	result.Peers = mapSlice(nm.Peers, func(p tailcfg.NodeView) netMapPeer {
		name := p.Name()
		if name == "" {
			name = p.Hostinfo().Hostname()
		}
		addresses := make([]string, p.Addresses().Len())
		for i, a := range p.Addresses().All() {
			addresses[i] = a.Addr().String()
		}
		return netMapPeer{netMapNode: netMapNode{Name: name, Addresses: addresses, NodeKey: p.Key().String(), MachineKey: p.Machine().String()}, Online: p.Online().Clone()}
	})
	return result
}

func buildNetMapSummary(lb *ipnlocal.LocalBackend) netMapSummary {
	nm := lb.NetMapWithPeers()
	if nm == nil {
		return netMapSummary{}
	}
	result := netMapSummary{Self: netMapNodeSummary{
		Name:      nm.SelfName(),
		Addresses: mapSliceView(nm.GetAddresses(), func(a netip.Prefix) string { return a.Addr().String() }),
	}}
	result.Peers = mapSlice(nm.Peers, func(peer tailcfg.NodeView) netMapNodeSummary {
		name := peer.Name()
		if name == "" {
			name = peer.Hostinfo().Hostname()
		}
		addresses := make([]string, peer.Addresses().Len())
		for i, address := range peer.Addresses().All() {
			addresses[i] = address.Addr().String()
		}
		return netMapNodeSummary{Name: name, Addresses: addresses, Online: peer.Online().Clone()}
	})
	return result
}

func mapSlice[T, M any](in []T, f func(T) M) []M {
	out := make([]M, len(in))
	for i, v := range in {
		out[i] = f(v)
	}
	return out
}
func mapSliceView[T, M any](in views.Slice[T], f func(T) M) []M {
	out := make([]M, in.Len())
	for i, v := range in.All() {
		out[i] = f(v)
	}
	return out
}
func generateHostname() string {
	tails, scales := words.Tails(), words.Scales()
	return fmt.Sprintf("%s-%s", tails[rand.IntN(len(tails))], scales[rand.IntN(len(scales))])
}

const logPolicyStateKey = "log-policy"

func getOrCreateLogPolicyConfig(store ipn.StateStore) *logpolicy.Config {
	if data, err := store.ReadState(logPolicyStateKey); err == nil {
		if config, err := logpolicy.ConfigFromBytes(data); err == nil {
			return config
		}
	}
	config := logpolicy.NewConfig(logtail.CollectionNode)
	_ = store.WriteState(logPolicyStateKey, config.ToBytes())
	return config
}

type noCORSTransport struct{ http.RoundTripper }

func (t *noCORSTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req.Header.Set("js.fetch:mode", "no-cors")
	response, err := t.RoundTripper.RoundTrip(req)
	if err == nil {
		response.StatusCode = http.StatusOK
		response.Status = http.StatusText(http.StatusOK)
	}
	return response, err
}

func makePromise(work func() (any, error)) js.Value {
	return js.Global().Get("Promise").New(js.FuncOf(func(_ js.Value, args []js.Value) any {
		resolve, reject := args[0], args[1]
		go func() {
			value, err := work()
			if err != nil {
				reject.Invoke(err.Error())
			} else {
				resolve.Invoke(value)
			}
		}()
		return nil
	}))
}
func rejectedPromise(message string) js.Value {
	return js.Global().Get("Promise").Call("reject", message)
}
func jsError(message string) js.Value { return js.Global().Get("Error").New(message) }
