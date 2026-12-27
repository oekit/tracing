package tracing

import (
	"strings"
	"testing"
)

// TestParseOTLPHTTPEndpoint_RejectsWhitespace 钉住 tracing#332：OTLP/HTTP 端点
// 外层/内部空白不再被 TrimSpace 静默放行，与 gRPC 侧「空白永远非法」纪律对齐。
func TestParseOTLPHTTPEndpoint_RejectsWhitespace(t *testing.T) {
	cases := []struct {
		name     string
		endpoint string
		insecure bool
		wantErr  bool
		wantMsg  string
	}{
		{"padded https rejected", "  https://host:4318  ", false, true, "whitespace"},
		{"padded scheme-less rejected", "  host:4318  ", true, true, "whitespace"},
		{"trailing newline rejected", "https://host:4318\n", false, true, "whitespace"},
		{"leading tab rejected", "\thttps://host:4318", false, true, "whitespace"},
		{"internal whitespace rejected", "https://host name:4318", false, true, "whitespace"},
		{"whitespace only rejected", "   ", false, true, "whitespace"},
		{"empty rejected", "", false, true, "empty OTLP/HTTP endpoint"},
		{"plain https accepted", "https://host:4318", false, false, ""},
		{"plain scheme-less accepted", "host:4318", true, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ep, err := parseOTLPHTTPEndpoint(tc.endpoint, tc.insecure)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseOTLPHTTPEndpoint(%q) = nil error (ep=%+v), want error", tc.endpoint, ep)
				}
				if tc.wantMsg != "" && !strings.Contains(err.Error(), tc.wantMsg) {
					t.Errorf("error should contain %q, got: %v", tc.wantMsg, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseOTLPHTTPEndpoint(%q) unexpected error: %v", tc.endpoint, err)
			}
		})
	}
}

// TestInit_HTTPPaddedEndpointRejected 钉住 Init 面：HTTP 侧 padded 端点同样
// 报错（与 gRPC 侧对齐），且错误不回显端点原值、无全局副作用。
func TestInit_HTTPPaddedEndpointRejected(t *testing.T) {
	cases := []struct {
		name     string
		endpoint string
		insecure bool
	}{
		{"padded https", "  https://host:4318  ", false},
		{"padded scheme-less", "  host:4318  ", true},
		{"padded secret query not echoed", "  https://host:4318?api_key=SECRET-TOKEN  ", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := installed.Load()
			_, err := Init(Config{
				ServiceName: "svc",
				Protocol:    ProtocolHTTP,
				Endpoint:    tc.endpoint,
				Insecure:    tc.insecure,
			})
			if err == nil {
				t.Fatal("Init with whitespace-padded HTTP endpoint must return an error (#332)")
			}
			if strings.Contains(err.Error(), "SECRET-TOKEN") {
				t.Errorf("Init error leaks endpoint content: %v", err)
			}
			if !strings.Contains(err.Error(), "whitespace") {
				t.Errorf("error should mention whitespace, got: %v", err)
			}
			if installed.Load() != before {
				t.Fatal("padded endpoint must fail before any global side effect")
			}
		})
	}
	// 对照：gRPC 侧 padded 端点维持拒绝（既有行为不回退）。
	if _, err := Init(Config{ServiceName: "svc", Protocol: ProtocolGRPC, Endpoint: "  host:4317  ", Insecure: true}); err == nil {
		t.Fatal("Init with padded gRPC endpoint must keep returning an error")
	}
}
