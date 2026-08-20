package webtailnet

import "testing"

func TestParseTarget(t *testing.T) {
	tests := []struct {
		in, url, addr string
	}{
		{"ws://devbox.example.ts.net", "ws://devbox.example.ts.net/connect", "devbox.example.ts.net:80"},
		{"ws://100.64.0.1:8080/connect?q=1", "ws://100.64.0.1:8080/connect?q=1", "100.64.0.1:8080"},
		{"ws://[fd7a:115c:a1e0::1]/connect", "ws://[fd7a:115c:a1e0::1]/connect", "[fd7a:115c:a1e0::1]:80"},
	}
	for _, test := range tests {
		got, err := ParseTarget(test.in)
		if err != nil || got.URL != test.url || got.Address != test.addr {
			t.Fatalf("ParseTarget(%q) = %+v, %v", test.in, got, err)
		}
	}
}

func TestParseTargetRejectsOuterTLSAndAmbiguousURLs(t *testing.T) {
	for _, in := range []string{"wss://host/connect", "http://host/connect", "ws:///connect", "ws://user@host/connect", "ws://host/connect#fragment"} {
		if _, err := ParseTarget(in); err == nil {
			t.Fatalf("ParseTarget(%q) succeeded", in)
		}
	}
}
