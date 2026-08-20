package client

import (
	"strings"
	"testing"

	remotev1 "github.com/FireflyTang/codex-remote-client/protocol/gen/go/codex/remote/v1"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestCanonicalProtoJSONShapeForEveryHostFrame(t *testing.T) {
	tests := []struct {
		name    string
		frame   *remotev1.Frame
		oldText string
		badText string
	}{
		{
			name:    "ServerHello",
			frame:   &remotev1.Frame{Payload: &remotev1.Frame_ServerHello{ServerHello: validServerHello("run", "conn")}},
			oldText: `"heartbeatIntervalMs":"10"`, badText: `"heartbeatIntervalMs":10`,
		},
		{
			name:    "Response",
			frame:   responseFrame("r", &remotev1.Response_GetHost{GetHost: &remotev1.GetHostResponse{}}),
			oldText: `"respondedAtUnixMs":"`, badText: `"respondedAtUnixMs":`,
		},
		{
			name:    "Event",
			frame:   &remotev1.Frame{Payload: &remotev1.Frame_Event{Event: &remotev1.Event{CodexId: "c", EventSeq: 2, Event: &remotev1.Event_WarningRaised{WarningRaised: &remotev1.WarningRaised{Warning: &remotev1.Warning{Message: "x"}}}}}},
			oldText: `"eventSeq":"2"`, badText: `"eventSeq":2`,
		},
		{
			name:    "Ping",
			frame:   &remotev1.Frame{Payload: &remotev1.Frame_Ping{Ping: &remotev1.Ping{Nonce: 3, SentAtUnixMs: 4}}},
			oldText: `"nonce":"3"`, badText: `"nonce":3`,
		},
		{
			name:    "Pong",
			frame:   &remotev1.Frame{Payload: &remotev1.Frame_Pong{Pong: &remotev1.Pong{Nonce: 5, PongSentAtUnixMs: 6}}},
			oldText: `"pongSentAtUnixMs":"6"`, badText: `"pongSentAtUnixMs":6`,
		},
		{
			name:    "Close enum",
			frame:   &remotev1.Frame{Payload: &remotev1.Frame_Close{Close: &remotev1.Close{Code: remotev1.CloseCode_CLOSE_CODE_SLOW_CONSUMER}}},
			oldText: `"code":"CLOSE_CODE_SLOW_CONSUMER"`, badText: `"code":15`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			raw, err := protojson.Marshal(test.frame)
			if err != nil {
				t.Fatal(err)
			}
			if err := validateCanonicalFrameJSON(raw); err != nil {
				t.Fatalf("canonical output rejected: %v\n%s", err, raw)
			}
			bad := strings.Replace(string(raw), test.oldText, test.badText, 1)
			if bad == string(raw) {
				t.Fatalf("test replacement %q absent in %s", test.oldText, raw)
			}
			// The Response mutation removes only the opening quote; remove its
			// corresponding closing quote to leave legal, non-canonical JSON.
			if test.name == "Response" {
				start := strings.Index(bad, test.badText) + len(test.badText)
				end := strings.IndexByte(bad[start:], '"')
				if end < 0 {
					t.Fatal("response number closing quote absent")
				}
				bad = bad[:start+end] + bad[start+end+1:]
			}
			if err := validateCanonicalFrameJSON([]byte(bad)); err == nil {
				t.Fatalf("non-canonical input accepted: %s", bad)
			}
		})
	}
}

func TestCanonicalProtoJSONRejectsNumericEnumNestedInEvent(t *testing.T) {
	raw := []byte(`{"event":{"codexId":"c","eventSeq":"1","warningRaised":{"warning":{"code":1,"message":"x"}}}}`)
	if err := validateCanonicalFrameJSON(raw); err == nil {
		t.Fatal("numeric nested enum accepted")
	}
}
