package tracing

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// TestParseOTLPHTTPEndpoint 端点解析（issue #23：下游配置面的三种写法）。
func TestParseOTLPHTTPEndpoint(t *testing.T) {
	cases := []struct {
		name       string
		endpoint   string
		insecure   bool
		wantHost   string
		wantBase   string
		wantSecure bool // true = https
		wantErr    bool
	}{
		{name: "base url", endpoint: "https://host", wantHost: "host", wantBase: "", wantSecure: true},
		{name: "base url with port", endpoint: "https://host:4318", wantHost: "host:4318", wantBase: "", wantSecure: true},
		{name: "base url with path", endpoint: "https://host/api/otel", wantHost: "host", wantBase: "/api/otel", wantSecure: true},
		{name: "http scheme is insecure", endpoint: "http://host:4318", wantHost: "host:4318", wantBase: "", wantSecure: false},
		{name: "http scheme with insecure true is consistent", endpoint: "http://host:4318", insecure: true, wantHost: "host:4318", wantBase: "", wantSecure: false},
		{name: "https scheme conflicts with insecure true", endpoint: "https://host:4318", insecure: true, wantErr: true},
		{name: "full signal url", endpoint: "https://host/api/public/otel/v1/traces", wantHost: "host", wantBase: "/api/public/otel/v1/traces", wantSecure: true},
		{name: "trailing slash trimmed", endpoint: "https://host/api/otel/", wantHost: "host", wantBase: "/api/otel", wantSecure: true},
		{name: "host port without scheme", endpoint: "otel-collector:4318", wantHost: "otel-collector:4318", wantBase: "", wantSecure: true},
		{name: "host port without scheme insecure", endpoint: "otel-collector:4318", insecure: true, wantHost: "otel-collector:4318", wantBase: "", wantSecure: false},
		{name: "empty", endpoint: "", wantErr: true},
		{name: "unsupported scheme", endpoint: "ftp://host/x", wantErr: true},
		{name: "missing host", endpoint: "https:///path", wantErr: true},
		{name: "embedded credentials", endpoint: "https://user:pass@host/x", wantErr: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseOTLPHTTPEndpoint(c.endpoint, c.insecure)
			if c.wantErr {
				if err == nil {
					t.Fatalf("parseOTLPHTTPEndpoint(%q) error = nil, want error", c.endpoint)
				}
				// 端点里的凭据不得出现在错误信息里
				if strings.Contains(err.Error(), "pass") || strings.Contains(err.Error(), "user:") {
					t.Errorf("error leaks endpoint credentials: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseOTLPHTTPEndpoint(%q) error = %v, want nil", c.endpoint, err)
			}
			if got.hostPort != c.wantHost {
				t.Errorf("hostPort = %q, want %q", got.hostPort, c.wantHost)
			}
			if got.basePath != c.wantBase {
				t.Errorf("basePath = %q, want %q", got.basePath, c.wantBase)
			}
			if got.insecure == c.wantSecure {
				t.Errorf("insecure = %v, want %v", got.insecure, !c.wantSecure)
			}
		})
	}
}

// TestParseOTLPHTTPEndpoint_RejectsQueryAndFragment 钉住 #99：URL 的
// query/fragment 不得被静默丢弃。query token 型鉴权（?api_key= / ?token=）
// 此前解析后凭空消失：Init 成功、导出请求到达后端但不带 token，后端 401、
// OTLP 重试耗尽数据全丢，而配置里的 token「明明配了」。与内嵌凭据同一
// 纪律——显式拒绝并指向 Config.Headers，不静默吞。
func TestParseOTLPHTTPEndpoint_RejectsQueryAndFragment(t *testing.T) {
	cases := []struct{ name, endpoint, noLeak string }{
		{"query is rejected not dropped", "https://host/api/otel?key=SECRET-TOKEN", "SECRET-TOKEN"},
		{"fragment is rejected not dropped", "https://host/api/otel#SECRET-FRAGMENT", "SECRET-FRAGMENT"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseOTLPHTTPEndpoint(tc.endpoint, false)
			if err == nil {
				t.Fatalf("parseOTLPHTTPEndpoint(%q) error = nil, want error（query/fragment 被静默丢弃 ⇒ 导出 401 无线索）", tc.endpoint)
			}
			if !strings.Contains(err.Error(), "Headers") {
				t.Errorf("error should point at Config.Headers, got: %v", err)
			}
			if strings.Contains(err.Error(), tc.noLeak) {
				t.Errorf("error leaks endpoint content %q: %v", tc.noLeak, err)
			}
		})
	}
}

// TestParseOTLPHTTPEndpoint_SchemelessPathRejected 钉住 #112：无 scheme 分支
// 不再静默吞路径段。"collector:4318/api/otel"（漏写 scheme 但带基址路径）此前
// 被整串当 host:port 收下、basePath 恒空，最终导出打 https://collector:4318/
// v1/traces 而 /api/otel 段无声丢失——Init 成功、导出 404 循环，与
// validateGRPCEndpoint「不合规输入报错，不静默断供」的既定纪律相悖。报错须
// 提示补 scheme，且不回显端点原值（无 scheme 形态也可能内嵌凭据）。
func TestParseOTLPHTTPEndpoint_SchemelessPathRejected(t *testing.T) {
	for _, endpoint := range []string{
		"collector:4318/api/otel", // 基址路径（issue #112 原始样例形态）
		"collector/api",           // 无端口带路径
		"collector:4318/",         // 尾斜杠同罪（路径段以 / 计）
	} {
		_, err := parseOTLPHTTPEndpoint(endpoint, false)
		if err == nil {
			t.Fatalf("parseOTLPHTTPEndpoint(%q) error = nil, want error（路径段被静默吞进 host:port ⇒ 导出 404 无线索）", endpoint)
		}
		if !strings.Contains(err.Error(), "scheme") {
			t.Errorf("error should point at explicit scheme, got: %v", err)
		}
	}
}

// TestParseOTLPHTTPEndpoint_SchemelessCredentialQueryFragment 钉住 #123：
// 无 scheme 分支此前只挡 "/"（#112 的路径段守卫），凭据（"@"）/query（"?"）/
// fragment（"#"）三道守卫全在 scheme 分支的 url.Parse 之后 ⇒ 无 scheme 形态
// 全部绕过：污染串原样进 hostPort，导出 URL 被转义成畸形主机名（Init 成功、
// 零报错、APM 全黑），或在导出器构造阶段报错并把 token/凭据原样回显进错误
// 信息。修复后两种写法必须同口径拒绝（同一份配置不再处置相反），错误文案
// 与 scheme 分支逐字一致且不回显端点原值。
func TestParseOTLPHTTPEndpoint_SchemelessCredentialQueryFragment(t *testing.T) {
	cases := []struct {
		name     string
		endpoint string
		secret   string
		wantMsg  string
	}{
		{
			name:     "query token is rejected",
			endpoint: "collector:4318?api_key=SECRET-TOKEN",
			secret:   "SECRET-TOKEN",
			wantMsg:  "must not carry query parameters; use Config.Headers instead",
		},
		{
			name:     "fragment is rejected",
			endpoint: "collector:4318#SECRET-FRAGMENT",
			secret:   "SECRET-FRAGMENT",
			wantMsg:  "must not carry a fragment; it is never sent to the server, use Config.Headers for auth",
		},
		{
			name:     "embedded credentials are rejected",
			endpoint: "user:pass@collector:4318",
			secret:   "user:pass",
			wantMsg:  "must not embed credentials; use Config.Headers instead",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseOTLPHTTPEndpoint(tc.endpoint, false)
			if err == nil {
				t.Fatalf("parseOTLPHTTPEndpoint(%q) error = nil, want error（无 scheme 形态漏过守卫：hostPort=%q）", tc.endpoint, got.hostPort)
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("error should be同口径 with scheme-form wording %q, got: %v", tc.wantMsg, err)
			}
			if strings.Contains(err.Error(), tc.secret) {
				t.Errorf("error leaks endpoint credentials %q: %v", tc.secret, err)
			}
		})
	}
	// 对照组：纯 host:port（文档明列的合法形态之一）不受守卫误伤。
	ep, err := parseOTLPHTTPEndpoint("otel-collector:4318", false)
	if err != nil {
		t.Fatalf("plain host:port rejected: %v", err)
	}
	if ep.hostPort != "otel-collector:4318" {
		t.Errorf("hostPort = %q, want %q", ep.hostPort, "otel-collector:4318")
	}
}

// TestInit_SchemelessEndpointWithQueryRejectedWithoutEcho 钉住 #123 的
// Init 级回归（E2E 面守卫）：无 scheme 端点携带 query token 时 Init 必须
// 显式失败，且错误信息不回显 token——此前静默通过，token 经导出器构造错误
// 原样回显进日志/告警系统。校验发生在解析层（导出器构造之前），无网络动作。
func TestInit_SchemelessEndpointWithQueryRejectedWithoutEcho(t *testing.T) {
	_, err := Init(Config{
		ServiceName: "svc",
		Endpoint:    "127.0.0.1:4318?api_key=SECRET-TOKEN",
		Protocol:    ProtocolHTTP,
	})
	if err == nil {
		t.Fatal("Init with scheme-less endpoint carrying query token must return an error (#123)")
	}
	if strings.Contains(err.Error(), "SECRET-TOKEN") {
		t.Errorf("Init error leaks endpoint token: %v", err)
	}
	if !strings.Contains(err.Error(), "Config.Headers") {
		t.Errorf("error should point at Config.Headers, got: %v", err)
	}
}

// TestParseOTLPHTTPEndpoint_HTTPSInsecureConflict 钉住 Config.Insecure 与
// 显式 scheme 的静默冲突：https:// 明确要求 TLS 而 Insecure=true 明确要求
// 明文——旧行为让 scheme 静默胜出（用户以为关了 TLS 实际仍加密）。修复后
// 解析层 fail-fast，错误点名 Config.Insecure 且不回显端点主机。
func TestParseOTLPHTTPEndpoint_HTTPSInsecureConflict(t *testing.T) {
	for _, endpoint := range []string{
		"https://secret-host.example:4318",
		"https://secret-host.example/api/otel/v1/traces",
	} {
		ep, err := parseOTLPHTTPEndpoint(endpoint, true)
		if err == nil {
			t.Fatalf("parseOTLPHTTPEndpoint(%q, true) error = nil, want conflict error", endpoint)
		}
		if !strings.Contains(err.Error(), "Config.Insecure") || !strings.Contains(err.Error(), "conflicts") {
			t.Errorf("error should name Config.Insecure conflict, got: %v", err)
		}
		if strings.Contains(err.Error(), "secret-host") {
			t.Errorf("conflict error should not echo endpoint host: %v", err)
		}
		if ep.hostPort != "" || ep.basePath != "" {
			t.Errorf("conflict must not yield a usable endpoint, got %+v", ep)
		}
	}

	// http:// + Insecure=true 一致（都明文）放行；无 scheme 由 Insecure 裁决。
	ep, err := parseOTLPHTTPEndpoint("http://host:4318", true)
	if err != nil {
		t.Fatalf("http:// with Insecure=true is consistent, got: %v", err)
	}
	if !ep.insecure {
		t.Error("http:// must be insecure")
	}
}

// TestInit_HTTPSInsecureConflictRejected Init 级 fail-fast（E2E 面）：
// https:// 端点 + Config.Insecure=true 必须在导出器构造之前报错返回，
// 不发起任何网络动作、不产生全局副作用。
func TestInit_HTTPSInsecureConflictRejected(t *testing.T) {
	p, err := Init(Config{
		ServiceName: "svc-conflict",
		Endpoint:    "https://localhost:4318",
		Protocol:    ProtocolHTTP,
		Insecure:    true,
	})
	if err == nil {
		t.Fatal("Init(https:// + Insecure=true) must fail fast, got nil error")
	}
	if p != nil {
		t.Fatalf("Init conflict must return nil provider, got %T", p)
	}
	if !strings.Contains(err.Error(), "Config.Insecure") {
		t.Errorf("error should name Config.Insecure, got: %v", err)
	}
}

// TestOTLPHTTPEndpoint_SignalPaths signal 路径推导：端点指到哪个 signal，
// 另一个按同前缀换名；否则基址后拼标准路径。
func TestOTLPHTTPEndpoint_SignalPaths(t *testing.T) {
	cases := []struct {
		name        string
		basePath    string
		wantTraces  string
		wantMetrics string
	}{
		{"bare base", "", "/v1/traces", "/v1/metrics"},
		{"base with path", "/api/otel", "/api/otel/v1/traces", "/api/otel/v1/metrics"},
		{"points at traces", "/api/public/otel/v1/traces", "/api/public/otel/v1/traces", "/api/public/otel/v1/metrics"},
		{"points at metrics", "/api/public/otel/v1/metrics", "/api/public/otel/v1/traces", "/api/public/otel/v1/metrics"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ep := otlpHTTPEndpoint{basePath: c.basePath}
			traces, metrics := ep.signalPaths()
			if traces != c.wantTraces {
				t.Errorf("traces path = %q, want %q", traces, c.wantTraces)
			}
			if metrics != c.wantMetrics {
				t.Errorf("metrics path = %q, want %q", metrics, c.wantMetrics)
			}
		})
	}
}

// TestResolveProtocol 协议归一化：缺省 grpc；未知取值报错（不静默回落）。
func TestResolveProtocol(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "", want: ProtocolGRPC},
		{in: "grpc", want: ProtocolGRPC},
		{in: "GRPC", want: ProtocolGRPC},
		{in: " http ", want: ProtocolHTTP},
		{in: "http", want: ProtocolHTTP},
		{in: "thrift", wantErr: true},
	}
	for _, c := range cases {
		got, err := resolveProtocol(c.in)
		if c.wantErr {
			if err == nil {
				t.Errorf("resolveProtocol(%q) error = nil, want error", c.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("resolveProtocol(%q) error = %v, want nil", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("resolveProtocol(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestInit_HTTPProtocol_ExportsWithHeaders 端到端：OTLP/HTTP 分支真的把 span
// 与 metric 发到 /v1/traces 与 /v1/metrics，且带上 Config.Headers。
//
// 这是 issue #23 的核心断言——此前 OTLP/HTTP 只能由下游自写装配，headers
// 根本无处可填。
func TestInit_HTTPProtocol_ExportsWithHeaders(t *testing.T) {
	var (
		mu       sync.Mutex
		paths    []string
		authSeen []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		authSeen = append(authSeen, r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := Config{
		ServiceName: "http-svc",
		Endpoint:    srv.URL,
		Protocol:    ProtocolHTTP,
		Headers:     map[string]string{"Authorization": "Bearer test-token"},
	}
	p, err := Init(cfg)
	if err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	impl, ok := p.(*providerImpl)
	if !ok {
		t.Fatalf("Init() returned unexpected provider type %T", p)
	}
	if impl.meterProvider == nil {
		t.Fatal("http protocol must install a meter provider (metrics must not silently disappear)")
	}

	// 打一个 span + 一个 counter，然后强制 flush
	_, span := otel.Tracer("test").Start(context.Background(), "op")
	span.End()
	counter, cerr := otel.Meter("test").Int64Counter("test.counter")
	if cerr != nil {
		t.Fatalf("Int64Counter error: %v", cerr)
	}
	counter.Add(context.Background(), 1)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := impl.tracerProvider.ForceFlush(ctx); err != nil {
		t.Fatalf("tracer ForceFlush error: %v", err)
	}
	if err := impl.meterProvider.ForceFlush(ctx); err != nil {
		t.Fatalf("meter ForceFlush error: %v", err)
	}
	_ = p.Shutdown(ctx)

	mu.Lock()
	defer mu.Unlock()
	gotPaths := make(map[string]bool, len(paths))
	for _, pth := range paths {
		gotPaths[pth] = true
	}
	if !gotPaths["/v1/traces"] {
		t.Errorf("no request to /v1/traces, got paths %v", paths)
	}
	if !gotPaths["/v1/metrics"] {
		t.Errorf("no request to /v1/metrics, got paths %v", paths)
	}
	for i, a := range authSeen {
		if a != "Bearer test-token" {
			t.Errorf("request %d Authorization header = %q, want %q", i, a, "Bearer test-token")
		}
	}
}

// TestInit_HTTPProtocol_GlobalSemantics http 分支的全局副作用与 grpc 分支
// 完全一致：传播器装上、meter provider 装上、旧 provider 被关闭。
//
// issue #23 的失效形态是「下游自写装配漏掉这些」——全是静默缺口，所以这里
// 逐条钉住。
func TestInit_HTTPProtocol_GlobalSemantics(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := Config{
		ServiceName: "http-svc",
		Endpoint:    srv.URL,
		Protocol:    ProtocolHTTP,
	}
	p1, err := Init(cfg)
	if err != nil {
		t.Fatalf("first Init() error: %v", err)
	}
	impl1, ok := p1.(*providerImpl)
	if !ok {
		t.Fatalf("Init() returned unexpected provider type %T", p1)
	}
	if impl1.meterProvider == nil {
		t.Error("http protocol must install a meter provider")
	}

	// 传播器：出站请求要带 traceparent，否则跨进程链路断（静默）
	carrier := propagation.MapCarrier{
		"traceparent": "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01",
	}
	extracted := otel.GetTextMapPropagator().Extract(context.Background(), carrier)
	if sc := trace.SpanContextFromContext(extracted); !sc.IsValid() {
		t.Error("expected global propagator to extract a valid span context from traceparent")
	}

	// 第二次 Init：旧 provider 必须被自动关闭
	p2, err := Init(cfg)
	if err != nil {
		t.Fatalf("second Init() error: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// 旧 provider 已被第二次 Init 关闭；原持有方重复 Shutdown 的
	// already-shutdown 结果收敛为成功（不把幂等结果当错误抛给调用方）。
	if err := p1.Shutdown(ctx); err != nil {
		t.Errorf("previous provider Shutdown should converge success after second Init, got: %v", err)
	}
	_ = p2.Shutdown(ctx)
}

// TestInit_UnknownProtocolRejected 协议名写错要报错，不能静默回落 grpc。
func TestInit_UnknownProtocolRejected(t *testing.T) {
	_, err := Init(Config{
		ServiceName: "svc",
		Endpoint:    "localhost:4317",
		Protocol:    "thrift",
	})
	if err == nil {
		t.Fatal("expected error for unknown protocol, got nil")
	}
	if !strings.Contains(err.Error(), "thrift") {
		t.Errorf("error should name the bad protocol, got: %v", err)
	}
}

// TestInit_GRPCDefaultUnchanged 既有 gRPC 调用方零改动仍可用：Protocol 留空
// 走 grpc 分支，装配语义不变。
func TestInit_GRPCDefaultUnchanged(t *testing.T) {
	p, err := Init(Config{
		ServiceName: "grpc-svc",
		Endpoint:    "localhost:4317",
		Insecure:    true,
	})
	if err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	impl, ok := p.(*providerImpl)
	if !ok {
		t.Fatalf("Init() returned unexpected provider type %T", p)
	}
	if impl.meterProvider == nil {
		t.Error("grpc default must still install a meter provider")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = p.Shutdown(ctx)
}
