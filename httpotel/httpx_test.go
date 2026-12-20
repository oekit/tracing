package httpotel

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

func TestTransport_Defaults(t *testing.T) {
	tr := Transport()
	if tr == nil {
		t.Fatal("Transport() returned nil")
	}
	if tr.MaxIdleConns != 100 {
		t.Errorf("MaxIdleConns = %d, want 100", tr.MaxIdleConns)
	}
	// #300：MaxIdleConnsPerHost 未设时标准库回落 DefaultMaxIdleConnsPerHost(2)，
	// 单 host 高并发出站连接反复建断（空闲池每 host 只留 2 条）。预置必须
	// 与 MaxIdleConns 同量，且满足 MaxIdleConns >= MaxIdleConnsPerHost。
	if tr.MaxIdleConnsPerHost != 100 {
		t.Errorf("MaxIdleConnsPerHost = %d, want 100 (stdlib default 2 starves the per-host idle pool, #300)", tr.MaxIdleConnsPerHost)
	}
	if tr.IdleConnTimeout.Seconds() != 90 {
		t.Errorf("IdleConnTimeout = %v, want 90s", tr.IdleConnTimeout)
	}
}

// TestTransport_WithMaxIdleConnsPerHost 钉住 #300 的调优入口：显式 per-host
// 值落位；超过预置 MaxIdleConns(100) 时全局上限联动抬升（否则 net/http 语义下
// per-host 上限被全局上限架空、永不生效）；零值 = 缺省兜底；负值构造期 panic。
func TestTransport_WithMaxIdleConnsPerHost(t *testing.T) {
	tr := Transport(WithMaxIdleConnsPerHost(200))
	if tr.MaxIdleConnsPerHost != 200 {
		t.Errorf("MaxIdleConnsPerHost = %d, want 200", tr.MaxIdleConnsPerHost)
	}
	if tr.MaxIdleConns < tr.MaxIdleConnsPerHost {
		t.Errorf("MaxIdleConns = %d < MaxIdleConnsPerHost = %d: per-host cap is inert under net/http semantics",
			tr.MaxIdleConns, tr.MaxIdleConnsPerHost)
	}

	// 零值 = 缺省兜底（与矩阵「零值=缺省」形态同律）
	if got := Transport(WithMaxIdleConnsPerHost(0)).MaxIdleConnsPerHost; got != 100 {
		t.Errorf("WithMaxIdleConnsPerHost(0) = %d, want preset default 100", got)
	}

	// 克隆语义：option 只作用于本次返回实例
	base := Transport()
	tuned := Transport(WithMaxIdleConnsPerHost(500))
	if base.MaxIdleConnsPerHost != 100 || tuned.MaxIdleConnsPerHost != 500 {
		t.Errorf("option leaked across Transport() calls: base=%d tuned=%d", base.MaxIdleConnsPerHost, tuned.MaxIdleConnsPerHost)
	}

	// 负值：编程错误，构造期 fail-fast（静默放行会退回缺省且零线索）
	defer func() {
		if r := recover(); r == nil {
			t.Error("WithMaxIdleConnsPerHost(-1) must panic (negative disables the idle pool without a contract)")
		}
	}()
	Transport(WithMaxIdleConnsPerHost(-1))
}

func TestWrapTransport_WrapsRoundTripper(t *testing.T) {
	base := http.DefaultTransport
	wrapped := WrapTransport(base)
	if wrapped == nil {
		t.Fatal("WrapTransport returned nil")
	}
	// 包装后应不再是原 RoundTripper
	if wrapped == base {
		t.Error("WrapTransport returned the same RoundTripper (not wrapped)")
	}
}

// TestTransport_InstrumentationContract 是 #79 的契约钉：Transport() 返回
// 裸 Transport（不含插桩，出站请求不注入 traceparent）；WrapTransport(
// Transport()) 才具备 OpenTelemetry 追踪（注入 traceparent）。函数级
// godoc 与包文档按此契约描述——若未来给 Transport() 偷偷加包装或
// WrapTransport 断链，本测试即红。
func TestTransport_InstrumentationContract(t *testing.T) {
	var sawTraceparent bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, sawTraceparent = r.Header["Traceparent"]
	}))
	defer srv.Close()

	// otelhttp 默认走 global tracer provider / global propagator（otel 默认
	// 两者均为 noop）：换成真实采样 provider + W3C TraceContext 传播器，
	// 使被包装 transport 产生的 span 有效并注入 traceparent。
	prevTP := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.AlwaysSample())))
	t.Cleanup(func() { otel.SetTracerProvider(prevTP) })
	prevProp := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTextMapPropagator(prevProp) })

	// 裸 Transport：零 span、零 traceparent 注入（文档明示的行为）。
	sawTraceparent = false
	bare := &http.Client{Transport: Transport()}
	req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := bare.Do(req)
	if err != nil {
		t.Fatalf("bare Transport Do: %v", err)
	}
	resp.Body.Close()
	if sawTraceparent {
		t.Error("bare Transport injected traceparent — Transport() must stay un-instrumented per #79 contract (godoc says bare)")
	}

	// WrapTransport(Transport())：注入 traceparent（文档承诺的组合用法）。
	sawTraceparent = false
	traced := &http.Client{Transport: WrapTransport(Transport())}
	req2, err := http.NewRequest(http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp2, err := traced.Do(req2)
	if err != nil {
		t.Fatalf("wrapped Transport Do: %v", err)
	}
	resp2.Body.Close()
	if !sawTraceparent {
		t.Error("WrapTransport(Transport()) did not inject traceparent — documented tracing path is broken")
	}
}
