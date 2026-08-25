package cli

import (
	"context"

	remotev1 "github.com/FireflyTang/codex-remote-protocol/gen/go/codex/remote/v1"
)

// Client is deliberately narrow so command parsing and presentation stay
// independent from the transport and embedded-tailnet implementations.
type Client interface {
	Do(context.Context, *remotev1.Request) (*remotev1.Response, error)
	Events() <-chan *remotev1.Event
	Done() <-chan struct{}
	Err() error
	CurrentView(codexID string) (*remotev1.CurrentView, bool)
	IsWatching(codexID string) bool
	Reconnect(context.Context) error
	ServerHello() *remotev1.ServerHello
	SetForegroundCodexIDs([]string)
	Close() error
}
