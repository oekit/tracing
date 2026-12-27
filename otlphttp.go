package tracing

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"unicode"

	pkgerrors "github.com/oekit/pkg/errors"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// OTLP/HTTP 的标准 signal 路径。
const (
	otlpHTTPTracesPath  = "/v1/traces"
	otlpHTTPMetricsPath = "/v1/metrics"
)

// otlpHTTPEndpoint 是解析后的 OTLP/HTTP 端点。
type otlpHTTPEndpoint struct {
	// hostPort "host:port"，传给 WithEndpoint。
	hostPort string
	// basePath 基址路径前缀（不含 signal 段），如 "/api/public/otel"。
	basePath string
	// insecure 是否走 http:// 而非 https://。
	insecure bool
}

// parseOTLPHTTPEndpoint 解析 OTLP/HTTP 端点。
//
// 接受三种写法（issue #23 的下游配置面就是这几种）：
//
//  1. 完整 signal URL —— "https://host/api/public/otel/v1/traces"：
//     signal 段原样保留，另一个 signal 按同前缀换名推导；
//  2. 基址 —— "https://host" / "https://host/api/public/otel"：
//     后接标准 signal 路径 /v1/traces 与 /v1/metrics；
//  3. 无 scheme 的 host:port —— "otel-collector:4318"：
//     scheme 由 Config.Insecure 决定。该形态不接受路径段：漏写 scheme 但
//     带基址路径（"collector:4318/api/otel"）直接报错并提示补 scheme（#112）
//     ——此前路径段被整串吞进 host:port、basePath 恒空，导出打到根路径，
//     /api/otel 段无声丢失（Init 成功、导出 404 循环），与 validateGRPCEndpoint
//     「不合规输入报错，不静默断供」的同一纪律相悖。
//
// 不接受 URL 内嵌凭据（http://user:pass@host）：凭据走 Config.Headers——
// URL 里的凭据会进访问日志、代理日志与错误栈。
//
// 同样不接受 query 与 fragment（#99）：此前二者被静默丢弃，query token 型
// 鉴权（?api_key= / ?token=）配置凭空消失——Init 成功、导出到后端却不带
// token，401/403 重试耗尽数据全丢，而配置里的 token「明明配了」。与内嵌
// 凭据同一纪律：显式报错并指向 Config.Headers（query 里的密钥同样会进
// 访问日志/代理日志）；fragment 本来就不会发给服务端，出现即配置错误。
//
// 统一解析路径（#123）：无 scheme 形态先补合成 scheme 再走同一条 url.Parse，
// 凭据/query/fragment/路径四类守卫全部作用于解析后的 URL 字段（此前无
// scheme 分支手写 strings.Contains 五连判、与 scheme 分支双份维护，漂移即
// fail-open）。错误经 endpoint.go 共享构造器产出，统一不回显端点原值。
//
// Config.Insecure 与显式 scheme 的冲突 fail-fast：Endpoint 自带 "https://"
// 而 Config.Insecure=true 时直接报错（"https" 明确要求 TLS，Insecure 明确
// 要求明文——旧行为让 scheme 静默胜出，用户以为关了 TLS 实际仍加密，配置
// 意图无声丢失）。"http://" 与 Insecure=true 一致放行；"http://" 配默认
// Insecure=false 保留为合法历史写法（scheme 显式写 http 即明文）；无 scheme
// 形态的 scheme 仍由 Config.Insecure 决定。
func parseOTLPHTTPEndpoint(endpoint string, insecure bool) (otlpHTTPEndpoint, error) {
	ep := otlpHTTPEndpoint{insecure: insecure}
	if endpoint == "" {
		return ep, errors.New("tracing: empty OTLP/HTTP endpoint")
	}
	// tracing#332：端点空白永远非法，不静默 TrimSpace——与 gRPC 侧 #133 同一
	// 纪律（静默 trim 会把「配置里写的是什么」与「实际拨的是什么」割裂开，
	// 同一配置错误换协议即从启动报错变静默成功）。此前先 TrimSpace 再
	// url.Parse，首尾空白被无声吃掉、Init 成功；url.Parse 见到的已是剪后串，
	// 「HTTP 的 url.Parse 对空白天然非法」的对齐论断失实。
	if strings.ContainsFunc(endpoint, unicode.IsSpace) {
		return ep, errEndpointWhitespace(ProtocolHTTP)
	}
	explicitScheme := strings.Contains(endpoint, "://")
	parseInput := endpoint
	if !explicitScheme {
		// 无 scheme 形态统一走同一条 url.Parse 路径：补合成 scheme 后解析，
		// host:port 落在 u.Host；带路径/凭据/query/fragment 的污染串由下方
		// 解析后字段守卫统一拦截（#112/#123 口径不漂移）。
		parseInput = "http://" + endpoint
	}
	u, err := url.Parse(parseInput)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			// 只回显内层原因，不回显原始 URL（可能带凭据/令牌）。
			return ep, pkgerrors.Wrapf(ue.Err, "tracing: invalid OTLP/HTTP endpoint")
		}
		return ep, errors.New("tracing: invalid OTLP/HTTP endpoint")
	}
	if explicitScheme {
		switch strings.ToLower(u.Scheme) {
		case "http":
			ep.insecure = true
		case "https":
			if insecure {
				return ep, errors.New("tracing: OTLP/HTTP endpoint scheme \"https\" conflicts with Config.Insecure=true — Insecure requests a plaintext channel; use an http:// endpoint or remove Insecure")
			}
			ep.insecure = false
		default:
			return ep, pkgerrors.Newf("tracing: unsupported OTLP/HTTP endpoint scheme %q (want http or https)", u.Scheme)
		}
	}
	if !explicitScheme && (u.Path != "" || u.RawPath != "") {
		// 漏写 scheme 且带路径：整串当 host:port 收下的话 basePath 恒空、
		// 路径段无声丢失 ⇒ 显式报错让调用方补 scheme（#112）。错误不回显
		// 端点原值——无 scheme 形态也可能内嵌凭据/令牌。
		return ep, errors.New("tracing: scheme-less OTLP/HTTP endpoint must be plain \"host:port\" (e.g. \"otel-collector:4318\"); a base path requires an explicit scheme (e.g. \"https://host:4318/api/otel\")")
	}
	if u.User != nil {
		return ep, errEndpointCredentials(ProtocolHTTP)
	}
	if u.RawQuery != "" || u.ForceQuery {
		// 不回显原值：query 里可能就是 token 本体（守卫文案单源见 endpoint.go，#182）。
		return ep, errEndpointQuery(ProtocolHTTP)
	}
	if u.Fragment != "" {
		return ep, errEndpointFragment(ProtocolHTTP)
	}
	if u.Host == "" {
		return ep, errors.New("tracing: OTLP/HTTP endpoint missing host")
	}
	ep.hostPort = u.Host
	ep.basePath = strings.TrimSuffix(u.Path, "/")
	return ep, nil
}

// signalPaths 推导 traces / metrics 的 URL 路径。
//
// 端点已指到某个 signal（以 /v1/traces 或 /v1/metrics 结尾）→ 该 signal 原样用，
// 另一个按同前缀换名；否则基址后拼标准 signal 路径。
func (e otlpHTTPEndpoint) signalPaths() (traces, metrics string) {
	base := e.basePath
	switch {
	case strings.HasSuffix(base, otlpHTTPTracesPath):
		return base, strings.TrimSuffix(base, otlpHTTPTracesPath) + otlpHTTPMetricsPath
	case strings.HasSuffix(base, otlpHTTPMetricsPath):
		return strings.TrimSuffix(base, otlpHTTPMetricsPath) + otlpHTTPTracesPath, base
	default:
		return base + otlpHTTPTracesPath, base + otlpHTTPMetricsPath
	}
}

// newHTTPExportingProviders 创建带 OTLP/HTTP 导出器的 Tracer/Meter Provider。
//
// 与 grpc 分支**同样的全局语义**：MeterProvider（含 Go runtime 指标）一并装上，
// 传播器由 Init 统一设置，被替换的旧 provider 由 Init 统一关闭——
// 「换协议」退回「换一条传输」，而不是「换一整套可观测性语义」。
//
// 此前 OTLP/HTTP 只能由下游绕开 tracing.Init 自写整套装配，漏掉传播器/
// 指标/旧 provider 关闭时全是**静默**缺口（链路断但不报错）。
func newHTTPExportingProviders(cfg Config, sampler sdktrace.Sampler, res *resource.Resource) (*sdktrace.TracerProvider, *metric.MeterProvider, error) {
	ep, parseErr := parseOTLPHTTPEndpoint(cfg.Endpoint, cfg.Insecure)
	if parseErr != nil {
		return nil, nil, parseErr
	}
	// TLS 面与矛盾面校验（#300）：insecure 以 endpoint scheme 裁决为准
	// （scheme 优先于 Config.Insecure），http:// 明文通道配 CA/客户端证书
	// 同样构造期报错。
	if err := checkTLSInsecureConflict(cfg, ep.insecure); err != nil {
		return nil, nil, err
	}
	tlsCfg, err := buildTLSConfig(cfg)
	if err != nil {
		return nil, nil, err
	}
	tracePath, metricPath := ep.signalPaths()

	// ---- tracing exporter ----
	// 连接选项四段同构装配与 gRPC 分支单源（applyCommonOpts，#182）：
	// Endpoint/URLPath/Insecure/Headers，差异只剩构造器属于哪条 signal。
	traceOpts := applyCommonOpts(ep.hostPort, tracePath, ep.insecure, cfg.Headers,
		otlptracehttp.WithEndpoint, otlptracehttp.WithURLPath, otlptracehttp.WithInsecure, otlptracehttp.WithHeaders)
	if tlsCfg != nil {
		traceOpts = append(traceOpts, otlptracehttp.WithTLSClientConfig(tlsCfg))
	}
	if d := exportTimeout(cfg.Tuning); d > 0 {
		traceOpts = append(traceOpts, otlptracehttp.WithTimeout(d))
	}
	traceExp, err := otlptrace.New(context.Background(), otlptracehttp.NewClient(traceOpts...))
	if err != nil {
		return nil, nil, pkgerrors.Wrapf(err, "tracing: create otlp http trace exporter")
	}

	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSampler(sampler),
		sdktrace.WithResource(res),
		sdktrace.WithSpanProcessor(sdktrace.NewBatchSpanProcessor(traceExp, batchSpanProcessorOptions(cfg.Tuning)...)),
	)

	// ---- metrics exporter（与 grpc 分支等价）----
	// ⭐ DisableMetrics=true ⇒ 不建 metrics 导出器（与 grpc 分支同一纪律）：
	// collector 侧无 metrics 管线时推送只会每 15s 换一条 Unimplemented 报错，
	// 且这些指标本就无处可去 ⇒ 关掉即止噪，待配好 metrics 管线后改回 false 即可恢复。
	if cfg.DisableMetrics {
		return tp, nil, nil
	}
	metricOpts := applyCommonOpts(ep.hostPort, metricPath, ep.insecure, cfg.Headers,
		otlpmetrichttp.WithEndpoint, otlpmetrichttp.WithURLPath, otlpmetrichttp.WithInsecure, otlpmetrichttp.WithHeaders)
	if tlsCfg != nil {
		metricOpts = append(metricOpts, otlpmetrichttp.WithTLSClientConfig(tlsCfg))
	}
	if d := exportTimeout(cfg.Tuning); d > 0 {
		metricOpts = append(metricOpts, otlpmetrichttp.WithTimeout(d))
	}
	metricExp, err := otlpmetrichttp.New(context.Background(), metricOpts...)
	if err != nil {
		_ = tp.Shutdown(context.Background()) // 回滚已创建的 trace provider
		return nil, nil, pkgerrors.Wrapf(err, "tracing: create otlp http metric exporter")
	}

	mp, err := assembleMeterProvider(metricExp, res, tp, metricsInterval(cfg.Tuning)) // 装配尾段与 grpc 分支共用（#110）
	if err != nil {
		return nil, nil, err
	}
	return tp, mp, nil
}
