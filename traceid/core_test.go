package traceid

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/trace"
)

// TestNewIDWithLength 长度可配生成契约（#366）：12 缺省同 NewID、32 位
// W3C 平台口径、越界（<=0 缺省 / >64 截上限）不打错不 panic、恒为十六进制。
func TestNewIDWithLength(t *testing.T) {
	hexRe := regexp.MustCompile(`^[0-9a-f]+$`)

	if got := NewID(); len(got) != IDLength {
		t.Fatalf("NewID 缺省长度 = %d，want %d", len(got), IDLength)
	}
	for _, tc := range []struct {
		n    int
		want int
	}{
		{n: 32, want: 32},          // W3C trace-id 口径
		{n: 12, want: 12},          // 缺省同形
		{n: 0, want: IDLength},     // 非法取缺省
		{n: -7, want: IDLength},    // 负数取缺省
		{n: 65, want: MaxIDLength}, // 超上限截取
		{n: 64, want: 64},          // 上限本身合法
	} {
		got := NewIDWithLength(tc.n)
		if len(got) != tc.want {
			t.Fatalf("NewIDWithLength(%d) 长度 = %d，want %d", tc.n, len(got), tc.want)
		}
		if !hexRe.MatchString(got) {
			t.Fatalf("NewIDWithLength(%d) = %q，非纯十六进制", tc.n, got)
		}
	}
	// 随机性抽查：两次生成不同（crypto/rand）——先落变量再比对
	//（SA4000 对直写同形表达式误报，两变量消除形）
	a, b := NewIDWithLength(32), NewIDWithLength(32)
	if a == b {
		t.Fatalf("两次生成同值 %q——随机源失效", a)
	}
}

// TestNilContextFallback 钉住 nil ctx 归一：错误处理路径上的 nil ctx
// 不得让 FromContext/SpanTraceFromContext/ContextWith nil 解引用 panic；
// 按 context.Background() 兜底（FromContext→""、SpanTrace→("",false)、
// ContextWith 返回可用 context 且注入值可读回）。
func TestNilContextFallback(t *testing.T) {
	if got := FromContext(nil); got != "" { //nolint:staticcheck // SA1012: nil ctx 归一契约测试
		t.Fatalf("FromContext(nil) = %q，want 空串", got)
	}
	if id, ok := SpanTraceFromContext(nil); ok || id != "" { //nolint:staticcheck // SA1012: nil ctx 归一契约测试
		t.Fatalf("SpanTraceFromContext(nil) = (%q, %v)，want (\"\", false)", id, ok)
	}
	ctx := ContextWith(nil, "trace-nil-ctx") //nolint:staticcheck // SA1012: nil ctx 归一契约测试
	if ctx == nil {
		t.Fatal("ContextWith(nil, ...) 返回 nil ctx")
	}
	if got := FromContext(ctx); got != "trace-nil-ctx" {
		t.Fatalf("FromContext(ContextWith(nil, ...)) = %q，want %q", got, "trace-nil-ctx")
	}
	// 兜底 Background 上无 OTel span：仍返回空结果且不 panic。
	if id, ok := SpanTraceFromContext(ctx); ok || id != "" {
		t.Fatalf("无 span 的兜底 ctx: got (%q, %v), want (\"\", false)", id, ok)
	}
}

// TestSpanTraceFromContext span 优先提取器契约（#366）：有效 span 返回
// (32 位 hex, true)；无 span 返回 ("", false)——hmw.WithTraceIDSource 的
// 注入面，签名即契约。
func TestSpanTraceFromContext(t *testing.T) {
	// 无 span：ok=false，不猜
	id, ok := SpanTraceFromContext(context.Background())
	if ok || id != "" {
		t.Fatalf("无 span 期望 (\"\", false)，got (%q, %v)", id, ok)
	}

	// 有效 span：TraceID 32 位 hex 全量返回
	tid, _ := trace.TraceIDFromHex("0102030405060708090a0b0c0d0e0f10")
	sid, _ := trace.SpanIDFromHex("1112131415161718")
	sc := trace.NewSpanContext(trace.SpanContextConfig{TraceID: tid, SpanID: sid, TraceFlags: trace.FlagsSampled})
	ctx := trace.ContextWithSpanContext(context.Background(), sc)
	got, ok := SpanTraceFromContext(ctx)
	if !ok {
		t.Fatal("有效 span 期望 ok=true")
	}
	if got != tid.String() {
		t.Fatalf("span trace = %q，want %q", got, tid.String())
	}
	if !strings.Contains(got, "01020304") {
		t.Fatalf("提取值 %q 不是该 span 的 TraceID", got)
	}

	// 无效 span context（无 TraceID）：ok=false
	invalid := trace.NewSpanContext(trace.SpanContextConfig{})
	ctxBad := trace.ContextWithSpanContext(context.Background(), invalid)
	if _, ok := SpanTraceFromContext(ctxBad); ok {
		t.Fatal("无 TraceID 的 span 期望 ok=false")
	}
}
