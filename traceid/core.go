package traceid

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"

	"github.com/oekit/logx"
	"go.opentelemetry.io/otel/trace"
)

const (
	// Key 是 trace_id 在 Hertz **RequestContext**（hertz）中的存储键名——
	// 字符串键，仅供 RequestContext.Set/Get 使用（hmw 标准栈的注入点）。
	//
	// ⚠️ 不要拿它当 context.WithValue 的键（#115）：标准 context.Context 的
	// 注入/提取必须走 ContextWith/FromContext——那边用的是未导出的类型化键
	// ctxKey，按 Key 写字面键存取可编译、但 FromContext 永远取不回，
	// trace_id 全链路静默断链且零报错。
	Key = "trace_id"

	// HeaderKey 是 trace_id 透传使用的请求/响应头名称。
	HeaderKey = "X-Trace-Id"

	// IDLength 是 trace_id 的标准长度（取自 UUID 前缀，碰撞概率极低）。
	IDLength = 12

	// MaxIDLength 是 trace_id 的长度上限（与 hmw validTraceID 白名单口径
	// 一致：非空、≤64、字符白名单）——超过按上限截取，不报错。
	MaxIDLength = 64
)

// ctxKey 是标准 context.Context 中存储 trace_id 的键类型。
// 使用独立类型避免与其他包的 context value 冲突。
type ctxKey struct{}

// nonNilCtx 把 nil ctx 归一为 context.Background()：错误处理路径上 ctx 常
// 为 nil（`if err != nil { ... ctx ... }`），FromContext/ContextWith/
// SpanTraceFromContext 都不应让 nil 解引用 panic（与 logx #97 同口径）。
func nonNilCtx(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// FromContext 从标准 context.Context 中提取 trace_id。
// 返回空字符串表示上下文中没有 trace_id（中间件未注册或尚未注入）。
// nil ctx 兜底 Background，返回空字符串而不 panic。
func FromContext(ctx context.Context) string {
	ctx = nonNilCtx(ctx)
	if v, ok := ctx.Value(ctxKey{}).(string); ok {
		return v
	}
	return ""
}

// ContextWith 将 trace_id 注入到标准 context.Context 中。
// 适用于 service 层、NATS publisher 等不持有 RequestContext 的场景需要向下传递 trace_id 时。
// nil ctx 兜底 Background（context.WithValue(nil, ...) 会 panic）。
func ContextWith(ctx context.Context, traceID string) context.Context {
	return context.WithValue(nonNilCtx(ctx), ctxKey{}, traceID)
}

// NewID 生成一条新的 trace_id（#102）：IDLength 位十六进制随机串
// （crypto/rand 驱动，与既有 X-Trace-Id 的「UUID 前缀」形态一致）。
// 本包是 trace_id 的唯一真相源，生成也归此包——hmw 标准栈与无框架入口
// （定时任务/MQ 消费等）都应经本函数取新 ID，避免第二生成点。OTel span
// 已在场时优先用 FromSpanContext 桥接 APM trace：日志 trace_id 与 APM
// trace 同源，双 ID 不断轨。
func NewID() string {
	return NewIDWithLength(IDLength)
}

// NewIDWithLength 生成指定长度的 trace_id（#366 平台口径适配）：缺省
// IDLength=12 位；部分平台按 W3C trace-id 形态取 32 位。n<=0 取 IDLength
// 缺省、n>MaxIDLength 截到上限——长度偏好不是错误条件，不做 fail-fast。
// 生成单源不变：本包是 trace_id 唯一真相源，hmw 标准栈与无框架入口都经
// 本函数族取新 ID，避免第二生成点。
func NewIDWithLength(n int) string {
	if n <= 0 || n > MaxIDLength {
		n = min(n, MaxIDLength)
		if n <= 0 {
			n = IDLength
		}
	}
	raw := make([]byte, (n+1)/2) // n 为奇数时向上取整，截尾保长度恒定
	if _, err := rand.Read(raw); err != nil {
		// crypto/rand.Read 自 Go 1.24 起保证填满且不返回错误（熵源不可用直接
		// panic 在其内部）；此分支仅为显式契约，理论不可达——trace_id 生成
		// 失败静默回退（返回空串/零串）会造成链路 ID 撞车，必须显式上抛
		panic(fmt.Sprintf("traceid: crypto/rand failed: %v", err))
	}
	return hex.EncodeToString(raw)[:n]
}

// FromSpanContext 把 OTel SpanContext 桥接为本包语义的 trace_id（#102）：
// 取 APM（OTel）侧的 32 位十六进制 TraceID。调用方经 ContextWith 注入后，
// logx 输出的 trace_id 与 APM trace 同源——「日志里的 trace_id 和 APM trace
// 对不上」的双 ID 断轨就此闭合。SpanContext 无效（无 trace）时返回空串，
// 与 FromContext 的空值口径一致。
//
// 反方向（X-Trace-Id → SpanContext）不提供：IDLength 位短 ID 不足 16 字节，
// 反推不出合法 OTel TraceID；跨进程恢复链路由 HTTP traceparent 头与 OTel
// 传播器承担，本包不做猜测式重建。
func FromSpanContext(sc trace.SpanContext) string {
	if !sc.HasTraceID() {
		return ""
	}
	return sc.TraceID().String()
}

// SpanTraceFromContext 从 ctx 提取 OTel span 的 TraceID（#366 span 优先桥）：
// 有效 span 返回 (32 位 hex, true)；无有效 span 返回 ("", false)。签名取
// (string, bool) 提取器形态，供 hmw.WithTraceIDSource 直接注入——hmw 由此
// 保持 otel-free（trace API 面归本包，R3 根依赖棘轮口径），span 在场时
// span trace 优先于客户端头与自生成 ID，APM 与日志 trace_id 同源。
// nil ctx 兜底 Background，返回 ("", false) 而不 panic。
func SpanTraceFromContext(ctx context.Context) (string, bool) {
	sc := trace.SpanContextFromContext(nonNilCtx(ctx))
	if !sc.HasTraceID() {
		return "", false
	}
	return sc.TraceID().String(), true
}

// init 向 logx 注册 trace 提取器。
// 这样 logx.Ctx* 方法能从 context 自动提取 trace_id，
// 而无需 logx 反向依赖本包或 middleware 包，打破潜在的循环依赖。
func init() {
	logx.SetTraceExtractor(FromContext)
}
