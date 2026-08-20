package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"time"

	clientpkg "github.com/FireflyTang/codex-remote-client/internal/client"
	remotev1 "github.com/FireflyTang/codex-remote-client/protocol/gen/go/codex/remote/v1"
)

type Runner struct {
	Client   Client
	Deadline time.Duration
	JSON     bool
	Stdout   io.Writer
	Stderr   io.Writer
	Changes  <-chan clientpkg.ConnectionChange
}

type RemoteError struct{ Err *remotev1.Error }

func (e *RemoteError) Error() string {
	return fmt.Sprintf("%s: %s", shortEnum(e.Err.GetCode().String()), e.Err.GetMessage())
}

type RequestError struct {
	RequestID string
	Err       error
}

func (e *RequestError) Error() string { return fmt.Sprintf("request_id=%s: %v", e.RequestID, e.Err) }
func (e *RequestError) Unwrap() error { return e.Err }

func (r *Runner) Call(ctx context.Context, request *remotev1.Request) (*remotev1.Response, error) {
	if request.GetRequestId() == "" {
		request.RequestId = newID()
	}
	fail := func(err error) (*remotev1.Response, error) {
		return nil, &RequestError{RequestID: request.GetRequestId(), Err: err}
	}
	if r.Client == nil {
		return fail(errors.New("client is not connected"))
	}
	now := time.Now()
	request.SentAtUnixMs = now.UnixMilli()
	if request.GetDeadlineUnixMs() == 0 {
		request.DeadlineUnixMs = now.Add(r.Deadline).UnixMilli()
	}
	callCtx, cancel := context.WithDeadline(ctx, time.UnixMilli(request.GetDeadlineUnixMs()))
	defer cancel()
	response, err := r.Client.Do(callCtx, request)
	if err != nil {
		return fail(err)
	}
	if remote := response.GetError(); remote != nil {
		return response, &RequestError{RequestID: request.GetRequestId(), Err: &RemoteError{Err: remote}}
	}
	return response, nil
}

func (r *Runner) ExecuteRequest(ctx context.Context, request *remotev1.Request) error {
	response, err := r.Call(ctx, request)
	if err != nil {
		return err
	}
	if r.JSON {
		return writeProtoJSON(r.Stdout, response)
	}
	renderResponse(r.Stdout, response)
	return nil
}

func (r *Runner) WatchRequest(ctx context.Context, request *remotev1.Request) error {
	response, err := r.Call(ctx, request)
	if err != nil {
		return err
	}
	if r.JSON {
		if err := writeEnvelope(r.Stdout, "response", "response", response); err != nil {
			return err
		}
	} else {
		renderResponse(r.Stdout, response)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-r.Client.Done():
			if err := r.Client.Err(); err != nil {
				return fmt.Errorf("connection closed: %w", err)
			}
			return errors.New("connection closed")
		case event, ok := <-r.Client.Events():
			if !ok {
				return errors.New("event stream closed")
			}
			if r.JSON {
				if err := writeEnvelope(r.Stdout, "event", "event", event); err != nil {
					return err
				}
			} else {
				renderEvent(r.Stdout, event)
			}
		}
	}
}

func (r *Runner) Execute(ctx context.Context, command string, args []string) error {
	request, err := BuildRequest(command, args, r.Stderr)
	if err != nil {
		return err
	}
	return r.ExecuteRequest(ctx, request)
}

func (r *Runner) Watch(ctx context.Context, args []string) error {
	request, err := BuildRequest("watch", args, r.Stderr)
	if err != nil {
		return err
	}
	return r.WatchRequest(ctx, request)
}

func newID() string {
	var data [16]byte
	if _, err := rand.Read(data[:]); err == nil {
		return hex.EncodeToString(data[:])
	}
	return fmt.Sprintf("req-%d", time.Now().UnixNano())
}
