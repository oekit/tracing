package httpotel

import (
	"net/http"
	"strconv"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

// maxIdleConnsPerHostDefault 是预置 Transport 的每 host 空闲连接上限。
// 与 MaxIdleConns 预置值同量：单 host 高并发是出站调用的主流形态，
// 标准库缺省的 DefaultMaxIdleConnsPerHost(2) 会让其余连接用完即关，
// 突发流量反复建连（TCP/TLS 握手风暴）。
const maxIdleConnsPerHostDefault = 100

// TransportOption 是 [Transport] 的可选参数集合（克隆调优入口）。
// 零值字段 = 保持预置缺省（与矩阵内「零值=缺省兜底」形态一致）。
type TransportOption struct {
	// MaxIdleConnsPerHost 每 host 空闲连接上限。零值 = 预置缺省
	// （maxIdleConnsPerHostDefault）；显式正值落位，且当其超过预置
	// MaxIdleConns(100) 时自动抬升 MaxIdleConns 至等于该值——net/http
	// 语义下 MaxIdleConns < MaxIdleConnsPerHost 会让 per-host 上限
	// 被全局上限架空、永不生效。
	MaxIdleConnsPerHost int
}

// TransportOptionFunc 配置 [TransportOption] 的函数形态。
type TransportOptionFunc func(*TransportOption)

// WithMaxIdleConnsPerHost 设置每 host 空闲连接上限。
// n == 0 保持预置缺省（maxIdleConnsPerHostDefault）；n < 0 是编程错误，
// 构造期 panic fail-fast——net/http 对负值的处理无契约保证，静默放行
// 会让「想调大却写成负数」退回缺省且零线索。
func WithMaxIdleConnsPerHost(n int) TransportOptionFunc {
	return func(o *TransportOption) {
		if n < 0 {
			panic("httpotel: WithMaxIdleConnsPerHost: n must be >= 0 (negative disables the idle pool without a contract); got " + strconv.Itoa(n))
		}
		o.MaxIdleConnsPerHost = n
	}
}

// Transport 返回一个预配置了默认参数的裸 *http.Transport。
//
// 返回值**不含** OpenTelemetry 插桩——直接把它挂到 http.Client 上，
// 出站请求零 span、零 traceparent 注入，与上下游链路静默断裂（#79）。
// 需要追踪时用 [WrapTransport] 包装：
//
//	client := &http.Client{Transport: WrapTransport(Transport())}
//
// 预置参数面向「单 host 高并发出站」的主流形态：MaxIdleConns 与
// MaxIdleConnsPerHost 同量 100——缺省不设 per-host 时标准库回落
// DefaultMaxIdleConnsPerHost(2)，空闲池每 host 只留 2 条，突发流量
// 反复建连/断连（#300）。需要调优时经变参克隆：
//
//	tr := httpotel.Transport(httpotel.WithMaxIdleConnsPerHost(200))
//
// 每次调用返回全新实例，选项只作用于本次克隆，不影响后续调用。
func Transport(opts ...TransportOptionFunc) *http.Transport {
	o := &TransportOption{}
	for _, fn := range opts {
		if fn != nil {
			fn(o)
		}
	}
	perHost := o.MaxIdleConnsPerHost
	if perHost == 0 {
		perHost = maxIdleConnsPerHostDefault
	}
	maxIdle := 100
	if perHost > maxIdle {
		// 联动抬升：全局上限低于 per-host 上限时 per-host 永不生效。
		maxIdle = perHost
	}
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		MaxIdleConns:          maxIdle,
		MaxIdleConnsPerHost:   perHost,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

// WrapTransport 为指定的 RoundTripper 包装 OpenTelemetry 链路追踪能力：
// 为每个出站 HTTP 请求创建 Trace Span，并注入/提取 traceparent 等传播头。
// 包内追踪能力的唯一入口——[Transport] 返回的是裸 Transport（#79）。
func WrapTransport(base http.RoundTripper) http.RoundTripper {
	return otelhttp.NewTransport(base)
}
