package hookotel

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/oekit/pkg/pathx"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// 指标名——三件套（请求数 / 耗时 / 失败数）。
//
// 命名走**通用** HTTP 客户端口径（http.client.*），不带任何 SDK 专名前缀：
// 本包服务于「任何只有 hook 的 HTTP SDK」，前缀一旦带上某家 SDK 的名字，
// 第二个消费方接入时就得改名或再造一套——正是本包要消灭的那种漂移。
const (
	// MetricRequests 是请求总数（每次调用记一次）。
	MetricRequests = "http.client.requests"
	// MetricDuration 是请求耗时（histogram，单位秒）。
	MetricDuration = "http.client.duration"
	// MetricFailures 是失败请求数（错误非空或状态码 >=400 时记一次）。
	MetricFailures = "http.client.failures"
)

// 属性名——全部有界（取值集合可枚举），不把 ID / 错误原文塞进标签。
const (
	// AttrMethod 是 HTTP 方法（GET/POST/...，闭集）。
	AttrMethod = "http.request.method"
	// AttrURLTemplate 是低基数 path 模板（折叠后的路径）。
	AttrURLTemplate = "url.template"
	// AttrStatusCode 是 HTTP 状态码（数值，闭集于 100–599）。
	AttrStatusCode = "http.response.status_code"
	// AttrStatusClass 是状态码大类（2xx/3xx/4xx/5xx，闭集）。
	AttrStatusClass = "http.response.status_class"
	// AttrErrorType 是错误的有界分类（闭集，不含错误原文）。
	AttrErrorType = "error.type"
)

// Observer 是本包的观测契约——**与具体 SDK 无关**的消费面。
//
// 形状与各 HTTP SDK 常见的观测接口一致（方法 / 路径 / 状态码 / 耗时 /
// 错误），但本包**不引用**任何下游类型：下游只需把自己的 hook 接到
// [Hook] 产出的回调上，或直接实现本接口传给 [Hook]。
//
// 消费方也可以自己实现本接口（例如把观测转到别的后端）——本包只保证
// 分类口径单源，不强制指标后端。
type Observer interface {
	// ObserveRequest 记录一次请求观测。
	//
	// 参数口径：method 是 HTTP 方法；path 是**已分类的低基数** path 模板
	// （[Hook] 负责分类后传入）；status 是 HTTP 状态码（无响应时为 0）；
	// duration 是请求耗时；err 是本次请求的错误（无错时为 nil）。
	ObserveRequest(method, path string, status int, duration time.Duration, err error)
}

// Recorder 是基于 OpenTelemetry metric API 的 [Observer] 实现。
//
// 三个 instrument 在构造期一次性建好，之后每次观测只做属性组装 + 记账，
// 不做条件分支之外的额外工作——观测点在请求热路径上，不能成为瓶颈。
//
// 并发安全：构造后只读，可安全并发调用。
type Recorder struct {
	requests metric.Int64Counter
	duration metric.Float64Histogram
	failures metric.Int64Counter
}

// NewRecorder 基于给定的 [metric.Meter] 构造 [Recorder]。
//
// meter 为 nil 时返回错误（fail-fast）——零值 meter 会让所有观测静默丢弃，
// 而「指标没上来」在生产上与「请求没发生」不可区分，必须在构造期暴露。
//
// 构造期建 instrument 失败时同样返回错误：instrument 缺失意味着该维度
// 的指标**永久**缺失（OTel 的 meter 不在失败后重试建），静默继续等于
// 交出一台永远不上报的客户端。
func NewRecorder(meter metric.Meter) (*Recorder, error) {
	if meter == nil {
		return nil, errors.New("hookotel: nil meter")
	}
	var (
		requests metric.Int64Counter
		duration metric.Float64Histogram
		failures metric.Int64Counter
		err      error
	)
	if requests, err = meter.Int64Counter(MetricRequests,
		metric.WithDescription("HTTP 客户端请求总数")); err != nil {
		return nil, err
	}
	if duration, err = meter.Float64Histogram(MetricDuration,
		metric.WithDescription("HTTP 客户端请求耗时（秒）"),
		metric.WithUnit("s")); err != nil {
		return nil, err
	}
	if failures, err = meter.Int64Counter(MetricFailures,
		metric.WithDescription("HTTP 客户端失败请求数")); err != nil {
		return nil, err
	}
	return &Recorder{requests: requests, duration: duration, failures: failures}, nil
}

// ObserveRequest 记录一次请求观测（[Observer] 接口实现）。
//
// 失败判定：错误非空 **或** 状态码 >=400 记一次失败——两类失败在运维侧
// 含义不同（前者是传输/调用层失败，后者是服务端拒绝），但都计入
// http.client.failures；两者的区分由 statusClass 与 errorType 属性承担。
//
// 状态码为 0（无响应，如连接失败）时 statusClass 记为 unknown，不是
// 2xx 之类——无响应的请求归不进任何 HTTP 状态类。
func (r *Recorder) ObserveRequest(method, path string, status int, duration time.Duration, err error) {
	attrs := attributes(method, path, status, err)

	r.requests.Add(context.Background(), 1, metric.WithAttributes(attrs...))
	r.duration.Record(context.Background(), duration.Seconds(), metric.WithAttributes(attrs...))
	if isFailure(status, err) {
		r.failures.Add(context.Background(), 1, metric.WithAttributes(attrs...))
	}
}

// attributes 组装本次观测的属性集合。
//
// 属性集合**恒定包含**五个键（缺失时填缺省值），不按条件裁剪——属性集
// 合并不稳定会让后端产生多条不同时序，得不偿失；缺省值本身有界
// （空串 / unknown），基数不增。
func attributes(method, path string, status int, err error) []attribute.KeyValue {
	return []attribute.KeyValue{
		attribute.String(AttrMethod, method),
		attribute.String(AttrURLTemplate, path),
		attribute.Int(AttrStatusCode, status),
		attribute.String(AttrStatusClass, StatusClass(status)),
		attribute.String(AttrErrorType, ErrorType(err)),
	}
}

// isFailure 判定一次请求是否计入失败数。
func isFailure(status int, err error) bool {
	return err != nil || status >= http.StatusBadRequest
}

// StatusClass 把 HTTP 状态码归到有界的大类。
//
// 取值集合：1xx / 2xx / 3xx / 4xx / 5xx / unknown（状态码越界或为 0）。
// 闭集 ⇒ 标签基数有界。
//
// 越界状态码（如 0 或 700）归 unknown 而不是造新类——造新类等于把
// 异常输入的基数引进标签。
func StatusClass(status int) string {
	switch {
	case status >= 100 && status < 200:
		return "1xx"
	case status >= 200 && status < 300:
		return "2xx"
	case status >= 300 && status < 400:
		return "3xx"
	case status >= 400 && status < 500:
		return "4xx"
	case status >= 500 && status < 600:
		return "5xx"
	default:
		return "unknown"
	}
}

// ErrorType 把错误归到有界的分类标签。
//
// 取值集合（闭集）：
//
//   - 空串       —— 无错误；
//   - timeout    —— 错误链里含 context.DeadlineExceeded 或 net.Error 的超时；
//   - canceled   —— 错误链里含 context.Canceled；
//   - network    —— 其它网络类错误（net.Error）；
//   - other      —— 其余一切错误。
//
// 刻意**不**把 err.Error() 原文当标签值：错误原文含 ID / URL 片段时
// 基数无界（每个对象一条时序），是 metrics 系统被打爆的典型原因。
// 排查要看具体错误原文时走日志 / trace，不走指标标签。
func ErrorType(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		if netErr.Timeout() {
			return "timeout"
		}
		return "network"
	}
	return "other"
}

// classifyPathDefault 是 hookotel 缺省分类口径单例：pathx 缺省启发式
// （纯数字段 / hex>=7）之上开启 UUID 形态段折叠（tracing#331）——UUID 主键
// API 不折叠即把对象 ID 原文塞进 url.template 标签，基数随对象数无界增长。
// 零非法配置，构造期不可能失败（与 pathx.defaultClassify 同款）。
var classifyPathDefault = func() *pathx.PathClassifier {
	c, err := pathx.NewPathClassifier(pathx.WithClassifyUUID())
	if err != nil {
		panic("hookotel: 缺省 path 分类器构造失败: " + err.Error())
	}
	return c
}()

// ClassifyPath 把请求 path 折叠成低基数模板（缺省口径）。
//
// 在 [pathx.ClassifyPath] 缺省启发式（纯数字段、hex 形态且长度 >=7 的段
// 折叠）之上开启 UUID 形态段（8-4-4-4-12）折叠（tracing#331）：UUID 主键
// 路径折叠到同一占位模板（/orders/{id}/items），否则每个对象一条标签值。
// 其余词段（含词形态高基数段）原样保留——需自写 classify 补充。
// 单独导出便于消费方在自己的 hook 里复用同一口径。
func ClassifyPath(path string) string {
	return classifyPathDefault.Classify(path)
}
