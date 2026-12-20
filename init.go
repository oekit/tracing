package tracing

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/oekit/logx"
	pkgerrors "github.com/oekit/pkg/errors"
	"go.opentelemetry.io/contrib/instrumentation/runtime"
	b3prop "go.opentelemetry.io/contrib/propagators/b3"
	otprop "go.opentelemetry.io/contrib/propagators/ot" //nolint:staticcheck // SA1019: OpenTracing 弃用留痕豁免（v1.48 终版仍可用）；缺省不引入，仅 Config.OpenTracing=true 时加入传播组合（#266）
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
)

// tlog 是本包的结构化日志出口（Delegating 懒解析：消费方 SetDefault 后
// 自动跟随）。
var tlog = logx.Delegating("tracing")

// metricExportInterval 是 OTLP 指标周期读取器的读取间隔（与旧
// obs-opentelemetry/provider 的 15s 默认值一致）。
const metricExportInterval = 15 * time.Second

// abandonShutdownTimeout 是被替换旧 provider 的兜底关闭超时。
const abandonShutdownTimeout = 5 * time.Second

// installed 保存最近一次 Init 成功安装的 provider。
// 再次 Init 会替换全局 TracerProvider/MeterProvider，被替换的旧 provider
// 若不主动关闭，其批量 span 处理器与 OTLP 导出器会随进程泄漏，
// 因此在新 Init 成功后自动关闭上一个 provider。
// ⚠️ 只沿这一条单链追踪**不够**关 meter 面（#68）：未产出 meterProvider 的
// Init（Endpoint 空 / DisableMetrics）按 #52 语义保留旧 meterProvider 活着
// 继续导出 ⇒ 单链上没有它的位置，等下一个产出 meterProvider 的 Init 替换
// 全局后，它就彻底无人引用了——meter 面另见 lastMeterProvider 链。
// initMu 是 Init 的进程级互斥（#100）：「创建→Set* 装全局→Swap/关前任」是
// 两步非原子序列，并发 Init 时「Set 顺序」与「Swap 顺序」相反
// （A.Set → B.Set → B.Swap → A.Swap）会让 A 的 Swap 拿到 pB 并将其 Shutdown，
// 而全局位最后由 B.Set 写为 pB ⇒ 全局 TracerProvider 指向已 Shutdown 僵尸，
// 之后所有业务 span 不再记录（IsRecording=false）且零报错。互斥把整个序列
// 圈进临界区：并发 Init 串行化，全局位永远指向活实例。
var initMu sync.Mutex

var installed atomic.Pointer[providerImpl]

// lastMeterProvider 单独追踪「最近一次**产出 meterProvider** 的 Init」
// （#68）：meter 面的关闭判据不能挂在 installed 单链上——
// 「metrics on→off→on」序列里，off 的 impl 没有 meterProvider（#52 语义下
// 第一个 on 的 meterProvider 仍持有全局位、必须活着），若只沿 installed
// 追踪，第二个 on 替换全局 meter 面后第一个 on 的 meterProvider 永久孤儿：
// 周期读取器（15s）与 runtime collector 每 15s 向旧 endpoint 导出直到进程
// 结束（ghost 指标流 + 泄漏 goroutine）。本次 Init 装了 meterProvider
// （= 全局 meter 面被本次替换）时，沿本链把上一个持 meterProvider 的 impl
// 的 meter 面关掉（shutdownOnce 幂等，重复关闭无害）。
var lastMeterProvider atomic.Pointer[providerImpl]

// Provider 是 tracing provider 的最小接口，仅暴露 Shutdown 能力。
// 用于解耦调用方对具体 OTel SDK 实现的直接依赖。
type Provider interface {
	Shutdown(ctx context.Context) error
}

// 导出协议常量（Config.Protocol 取值）。
const (
	// ProtocolGRPC OTLP/gRPC 导出协议——Config.Protocol 的缺省值。
	ProtocolGRPC = "grpc"
	// ProtocolHTTP OTLP/HTTP 导出协议。Langfuse / SaaS 类观测后端基本只提供
	// HTTP 接收端，走这条分支。
	ProtocolHTTP = "http"
)

// Config 是 OpenTelemetry Provider 的配置。
type Config struct {
	// ServiceName 服务名称，如 "wechat"、"fuxi_engine"。**必填**：写入
	// resource 的 service.name 属性；空串会让显式注入的空值按 otel Merge
	// 契约（「b 覆盖 a，即使 b 的值为空」）压过 OTEL_RESOURCE_ATTRIBUTES
	// 与 resource.Default 的 unknown_service，全部 span/metric 按空服务名
	// 聚合且零报错（#168）。空值 Init 直接报错 fail-fast，与
	// SampleRate 负值 / 未知 Protocol 同口径。
	ServiceName string

	// Endpoint OTLP 端点。
	//
	// grpc 协议：host:port 形态，如 "otel-collector:4317"；URL 形态
	// （含 "://" 或 "/"）直接报错（#98，URL 端点请设 Protocol:"http"）。
	// http 协议：接受完整 signal URL（"https://host/api/otel/v1/traces"）、
	// 基址（"https://host"、"https://host/api/otel"）或无 scheme 的
	// host:port（"otel-collector:4318"）；详见 otlphttp.go 的推导规则。
	//
	// 为空时不创建 OTLP 导出器、不发起任何网络连接，仅安装本地 provider。
	Endpoint string

	// Insecure 是否跳过 TLS（本地开发用 true，生产用 false）。
	// http 协议下 Endpoint 自带 scheme 时以 scheme 为准（http:// 即不加密）。
	// 与 CAFile/CA/ClientCert/ClientKey 互斥（构造期报错）：明文通道没有
	// TLS 配置面可言，静默忽略会让「配了 CA 却没生效」零线索。
	Insecure bool

	// CAFile 是 CA 证书 PEM 文件路径（自签/私有 CA 的 collector 接入）。
	// 与 CA（PEM 内联）二选一，同设报错；解析失败构造期报错不静默回落。
	// 全部 TLS 字段为零值 = 既有行为（系统根证书），零行为漂移。
	// grpc 协议经 credentials.NewTLS 落 WithTLSCredentials；http 协议落
	// WithTLSClientConfig（MinVersion TLS 1.2）。两协议同步生效。
	CAFile string

	// CA 是 CA 证书 PEM 内联文本（yaml 里用字面量块 | 书写多行证书）。
	// 与 CAFile 二选一；语义与约束同 CAFile。
	CA string

	// ClientCert 是 mTLS 客户端证书 PEM 内联文本。与 ClientKey 成对设置
	// （单独其一报错）；collector 端要求客户端证书时使用。
	ClientCert string

	// ClientKey 是 mTLS 客户端私钥 PEM 内联文本。与 ClientCert 成对设置；
	// 属配置面——本包不会把私钥写进日志或错误信息。
	ClientKey string

	// SampleRate 采样率，0.0~1.0。
	// 0 < SampleRate < 1.0 时启用 ParentBased(TraceIDRatioBased) 采样；
	// SampleRate >= 1.0 或 == 0 均为全量采样——0 会打 WARN 说明「=全量」
	// （运维把采样率写成 0 常是想要「不采样」或「用默认」，静默全量在
	// 高 QPS 服务上表现为成本暴涨，#59）；负值/NaN 直接报错，不再静默
	// 全量（与「未知 Protocol 直接报错不静默回落」同一设计哲学）。
	SampleRate float64

	// Protocol 导出协议：ProtocolGRPC（缺省）/ ProtocolHTTP。
	//
	// 两种协议下 Init 的全局副作用完全一致——TracerProvider + MeterProvider
	// （含 Go runtime 指标）+ 传播器 + 关闭被替换的旧 provider，差别只在
	// 传输层。未知取值直接报错，不静默回落 grpc（静默回落会让「协议名写错」
	// 表现为「连不上」而不是「协议名错了」）。
	Protocol string

	// Headers 随每次导出请求带上的附加头（认证等）。
	//
	// 两种协议都生效：http 形态是 HTTP 头，grpc 形态是 gRPC metadata。
	// 属配置面——本包不会把头写进日志或错误信息。
	Headers map[string]string

	// DisableMetrics 不导出 OTLP Metrics（含 Go runtime 指标）。
	//
	// 零值 false = **保持既有行为**（导出 metrics）——新增字段不改任何既有调用方的
	// 行为面（无 opt-in 陷阱）。
	//
	// 什么时候该置 true：**collector 侧没有 metrics 管线**时。OTel collector 只为
	// 配了管线的 signal 注册 gRPC service；没有 metrics 管线时它对 MetricsService 回
	// `Unimplemented: unknown service ...MetricsService`，而本包的周期读取器每 15s
	// 推一次 ⇒ 表现为「服务正常但日志每 15s 一条导出失败」。
	// 此时 metrics 本来也无处可去（collector 会丢弃）⇒ 关掉推送即**止噪**，
	// 待 collector 配好 metrics 管线后把该字段改回 false 即可恢复。
	//
	// 置 true 时：不创建 OTLP Metrics 导出器、不启动 Go runtime 指标采集、
	// 全局 MeterProvider 保持 noop（业务侧 otel.Meter 打点照常可用，只是不导出）。
	DisableMetrics bool

	// OpenTracing 是否在默认传播器组合里保留 OpenTracing 互操作项
	// （`ot-tracer-traceid` / `ot-tracer-spanid` / `ot-tracer-sampled` 头）。
	//
	// 零值 false = **缺省不带 OpenTracing**（v0.7.0 起）：上游
	// go.opentelemetry.io/contrib/propagators/ot 已宣告弃用（v1.48.0 为终版），
	// 缺省组合收敛为 B3 + W3C Baggage + W3C TraceContext（#266）。
	// ⚠️ 这是**默认值变更**（契约面 breaking，CHANGELOG 带 BREAKING 标注）：
	// v0.6.x 缺省组合含 OpenTracing，v0.7.0 起缺省不含 ⇒ 与 OpenTracing 格式
	// 上游对接的服务**必须**显式置 true 才能继续解析 `ot-tracer-*` 头。
	//
	// 置 true 时 `otprop.OT{}` 进入组合，且插在 B3 之后、Baggage/TraceContext
	// 之前——与 v0.6.x 历史组合**逐位同序** ⇒ 多格式并存时的解析优先级不变。
	//
	// 本开关是**过渡手段**：上游包已终版，后续版本会连同本开关与该依赖一并
	// 移除（届时上游对接面必须已迁到 W3C TraceContext）。
	OpenTracing bool

	// Tuning 是 OTel SDK 批处理/导出/指标读取的调优参数（零值 = SDK/历史
	// 缺省兜底，字段级语义见 Tuning）。仅 Endpoint 非空（存在导出管线）时
	// 适用；Endpoint 为空的本地 provider 无导出管线，Tuning 不适用即忽略。
	// 负值是配置错误，Init 构造期报错（与 SampleRate 负值同口径）。
	Tuning Tuning
}

// Init 初始化 OpenTelemetry 全局 TracerProvider、Propagator（Endpoint 非空时
// 还包含 MeterProvider 与 Go runtime 指标采集），返回 Provider 接口用于
// 关闭时 flush。进程退出前调用 provider.Shutdown(ctx) 确保数据 flush。
//
// 行为说明：
//   - Propagator: B3 + W3C Baggage + TraceContext（缺省）——v0.7.0 起缺省
//     **摘除了 OpenTracing**（上游 propagators/ot 已弃用、v1.48.0 为终版；
//     #266）；仍需 OpenTracing 互操作（`ot-tracer-*` 头）的服务置
//     Config.OpenTracing=true 即恢复 v0.6.x 的组合
//   - 采样: 0 < SampleRate < 1.0 → ParentBased(TraceIDRatioBased(rate))；
//     SampleRate >= 1.0 或 == 0 → 全量采样（0 会打 WARN 提示显式写 1.0）；
//     负值/NaN 是配置错误，直接报错（不静默全量）
//   - Endpoint 非空时同时初始化 OTLP Metrics（15s 周期读取 + runtime 指标）；
//     Endpoint 为空时跳过导出器初始化，不产生网络连接
//   - 导出协议由 Config.Protocol 选：grpc（缺省）/ http。**两条分支的全局
//     副作用完全相同**——传播器、指标、旧 provider 关闭都不因换协议而丢失
//   - 重复调用 Init 会替换全局 provider 并自动关闭被替换的旧 provider，
//     但关闭与全局替换**对称**（#50/#52/#58/#68）：本次未产出 meterProvider
//     （Endpoint 为空 / DisableMetrics=true）时，旧的 MeterProvider 不关闭、
//     继续持有全局位导出——全局 otel.GetMeterProvider() 永远指向活实例，
//     不会出现指向已 Shutdown 僵尸实例的窗口。被替换 provider 的原持有方
//     再调用 Shutdown：tracer 面会得到 already-shutdown 类错误（可安全
//     忽略）；meter 面在「仍持有全局位」的情形下**不关、不打错**（#121——
//     关它等于杀掉全局指标，全局位由 Init/全局注册策略管理，跳过语义见
//     Shutdown 的说明）。meter 面的关闭沿「最近产出 meterProvider 的 Init」
//     链追踪（#68）：「on→off→on」序列中第一个 on 的 MeterProvider 会在
//     第二个 on 替换全局后被关闭，不再永久孤儿导出。常规服务应只 Init 一次
//   - 并发调用 Init 由包级互斥串行化（#100）：「创建→Set*→Swap/关前任」
//     整个序列在临界区内，全局位不会因两步序列交错而指向已 Shutdown 僵尸
func Init(cfg Config) (Provider, error) {
	initMu.Lock()
	defer initMu.Unlock()

	// ServiceName 必填（#168）：空串写进 resource 会以「最后一个 detector」
	// 身份压过 OTEL_RESOURCE_ATTRIBUTES 与 resource.Default（Merge 契约：
	// b 覆盖 a 即使值为空），表现为「运维在环境变量里配的 service.name
	// 静默失效、全部 span 按空服务名聚合」。校验先于任何全局副作用。
	if cfg.ServiceName == "" {
		return nil, errors.New("tracing: ServiceName is required (it is written as resource service.name; " +
			"an empty value would silently override OTEL_RESOURCE_ATTRIBUTES and resource.Default)")
	}
	if err := validateSampleRate(cfg.SampleRate); err != nil {
		return nil, err
	}
	if err := validateTuning(cfg.Tuning); err != nil {
		return nil, err
	}
	if cfg.SampleRate == 0 {
		tlog.Warn("SampleRate=0 按全量采样处理（不是「不采样」也不是「用默认」）；"+
			"确认要全量请显式写 1.0，要按比例采样请写 0<r<1.0",
			"sample_rate", cfg.SampleRate, "service", cfg.ServiceName)
	}

	sampler := buildSampler(cfg.SampleRate)
	res := newResource(cfg)

	p := &providerImpl{}
	if cfg.Endpoint == "" {
		// 无导出目标：仅安装本地 provider，不创建导出器、不发起网络连接
		p.tracerProvider = sdktrace.NewTracerProvider(
			sdktrace.WithSampler(sampler),
			sdktrace.WithResource(res),
		)
	} else {
		tp, mp, err := newExportingProviders(cfg, sampler, res)
		if err != nil {
			return nil, err
		}
		p.tracerProvider = tp
		p.meterProvider = mp
	}

	otel.SetTracerProvider(p.tracerProvider)
	if p.meterProvider != nil {
		otel.SetMeterProvider(p.meterProvider)
	}
	otel.SetTextMapPropagator(defaultPropagator(cfg.OpenTracing))

	// 关闭被本次 Init 替换的旧 provider（其已不再被全局引用，继续运行只会泄漏）
	// ⚠️ 关闭必须与全局替换**对称**（#50/#52），且 tracer / meter 两面**分链
	// 追踪**（#68）：
	//   - tracer 面始终被本次替换 ⇒ 上一任 impl 的 tracerProvider 照常关闭；
	//   - meter 面：本次未产出 meterProvider（Endpoint 为空 / DisableMetrics=true）
	//     时全局 MeterProvider 仍指向旧实例，谁都不能关（#52）；本次产出时，
	//     要关的是**上一个产出 meterProvider 的 impl**（lastMeterProvider 链）
	//     ——不是上一任 impl：on→off→on 序列里上一任（off）没有 meter 面，
	//     真正被替换出局的是更早那个 on 的 meterProvider（#68 孤儿）。
	if prev := installed.Swap(p); prev != nil {
		// re-Init 的已知代价必须留痕（#170）：构造期固化了 tracer 的
		// instrumentation（gormotel.NewPlugin、otelhttp、hertzotel 等拿到的
		// 是旧 provider 的 tracer）在旧 provider Shutdown 后 span 静默不再
		// 导出——SDK 不报错、本包此前也不打日志，「APM 全黑」零线索。
		tlog.Warn("re-Init: instrumentation constructed before/between Init calls " +
			"(gormotel.NewPlugin, otelhttp, hertzotel.NewServerTracing, ...) caches the previous " +
			"TracerProvider — rebuild it after re-Init or its spans silently stop exporting (#170)")
		abandonCtx, cancel := context.WithTimeout(context.Background(), abandonShutdownTimeout)
		defer cancel()
		_ = prev.tracerProvider.Shutdown(abandonCtx) // tracer 面始终被本次替换
	}
	if p.meterProvider != nil {
		if prevMP := lastMeterProvider.Swap(p); prevMP != nil && prevMP.meterProvider != nil {
			abandonCtx, cancel := context.WithTimeout(context.Background(), abandonShutdownTimeout)
			defer cancel()
			_ = prevMP.meterProvider.Shutdown(abandonCtx) // 已出局，尽力关闭即可
		}
	}
	return p, nil
}

// newExportingProviders 按 Config.Protocol 选导出器分支，返回带 OTLP 导出器的
// Tracer/Meter Provider。两条分支产出的结构一致——下游拿到的都是「装了指标、
// 装了传播器、旧 provider 会被关掉」的完整装配，差别只在传输层。
func newExportingProviders(cfg Config, sampler sdktrace.Sampler, res *resource.Resource) (*sdktrace.TracerProvider, *metric.MeterProvider, error) {
	protocol, err := resolveProtocol(cfg.Protocol)
	if err != nil {
		return nil, nil, err
	}
	if protocol == ProtocolHTTP {
		return newHTTPExportingProviders(cfg, sampler, res)
	}
	return newGRPCExportingProviders(cfg, sampler, res)
}

// resolveProtocol 归一化 Protocol 取值：空 → grpc；大小写与空白不敏感。
// 未知取值报错而非静默回落 grpc——回落会让「协议名写错」表现为「连不上」。
func resolveProtocol(p string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "", ProtocolGRPC:
		return ProtocolGRPC, nil
	case ProtocolHTTP:
		return ProtocolHTTP, nil
	default:
		return "", pkgerrors.Newf("tracing: unsupported protocol %q (want %q or %q)", p, ProtocolGRPC, ProtocolHTTP)
	}
}

// newGRPCExportingProviders 创建带 OTLP gRPC 导出器的 Tracer/Meter Provider。
// tracing 与 metrics 共用 Config.Endpoint 与 Insecure 配置。
func newGRPCExportingProviders(cfg Config, sampler sdktrace.Sampler, res *resource.Resource) (*sdktrace.TracerProvider, *metric.MeterProvider, error) {
	if err := validateGRPCEndpoint(cfg.Endpoint); err != nil {
		return nil, nil, err
	}
	// TLS 面与矛盾面校验（#300）：明文通道配 CA/客户端证书是配置错误，
	// 构造期报错；全零值 TLS 字段返回 nil tlsCfg ⇒ 走既有缺省 creds 面。
	if err := checkTLSInsecureConflict(cfg, cfg.Insecure); err != nil {
		return nil, nil, err
	}
	tlsCfg, err := buildTLSConfig(cfg)
	if err != nil {
		return nil, nil, err
	}

	// ---- tracing exporter ----
	traceOpts := applyCommonOpts(cfg.Endpoint, "", cfg.Insecure, cfg.Headers,
		otlptracegrpc.WithEndpoint, nil, otlptracegrpc.WithInsecure, otlptracegrpc.WithHeaders)
	if creds := grpcCredentials(tlsCfg); creds != nil {
		traceOpts = append(traceOpts, otlptracegrpc.WithTLSCredentials(creds))
	}
	if d := exportTimeout(cfg.Tuning); d > 0 {
		traceOpts = append(traceOpts, otlptracegrpc.WithTimeout(d))
	}
	traceExp, err := otlptrace.New(context.Background(), otlptracegrpc.NewClient(traceOpts...))
	if err != nil {
		return nil, nil, pkgerrors.Wrapf(err, "tracing: create otlp trace exporter")
	}

	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSampler(sampler),
		sdktrace.WithResource(res),
		sdktrace.WithSpanProcessor(sdktrace.NewBatchSpanProcessor(traceExp, batchSpanProcessorOptions(cfg.Tuning)...)),
	)

	// ---- metrics exporter（与旧 provider 默认行为等价）----
	// ⭐ DisableMetrics=true ⇒ 不建 metrics 导出器（collector 侧无 metrics 管线时
	// 推送只会每 15s 换一条 Unimplemented 报错，且这些指标本就无处可去）。
	if cfg.DisableMetrics {
		return tp, nil, nil
	}
	metricOpts := applyCommonOpts(cfg.Endpoint, "", cfg.Insecure, cfg.Headers,
		otlpmetricgrpc.WithEndpoint, nil, otlpmetricgrpc.WithInsecure, otlpmetricgrpc.WithHeaders)
	if creds := grpcCredentials(tlsCfg); creds != nil {
		metricOpts = append(metricOpts, otlpmetricgrpc.WithTLSCredentials(creds))
	}
	if d := exportTimeout(cfg.Tuning); d > 0 {
		metricOpts = append(metricOpts, otlpmetricgrpc.WithTimeout(d))
	}
	metricExp, err := otlpmetricgrpc.New(context.Background(), metricOpts...)
	if err != nil {
		_ = tp.Shutdown(context.Background()) // 回滚已创建的 trace provider
		return nil, nil, pkgerrors.Wrapf(err, "tracing: create otlp metric exporter")
	}

	mp, err := assembleMeterProvider(metricExp, res, tp, metricsInterval(cfg.Tuning))
	if err != nil {
		return nil, nil, err
	}
	return tp, mp, nil
}

// assembleMeterProvider 是 gRPC 与 HTTP 两条导出分支共用的 MeterProvider
// 装配尾段（#110，两处逐字复制收敛于此）：周期读取器包住 metrics 导出器 →
// 建 provider → 启动 Go runtime 指标采集；启动失败时回滚本次与入参 tp 的
// trace 面，不返回半装配实例。「必须显式指定 provider」的关键注释随实现
// 单点维护：
//
//	runtime.Start 必须显式指定 provider——无参 runtime.Start() 在调用时刻
//	捕获 otel.GetMeterProvider()，此刻全局还是 noop（SetMeterProvider 在
//	Init 返回后才执行），runtime 指标全部静默丢失；重复 Init 时则挂到
//	上一轮已被 Shutdown 的 provider 上同样丢失
//
// interval 是周期读取间隔（Config.Tuning.MetricsIntervalSec 经 metricsInterval
// 单源换算，#300；零值 = 历史 15s 缺省，此前写死在本函数的
// metricExportInterval 常量引用移至该换算单源）。
func assembleMeterProvider(metricExp metric.Exporter, res *resource.Resource, tp *sdktrace.TracerProvider, interval time.Duration) (*metric.MeterProvider, error) {
	reader := metric.WithReader(metric.NewPeriodicReader(metricExp, metric.WithInterval(interval)))
	mp := metric.NewMeterProvider(reader, metric.WithResource(res))
	if err := runtime.Start(runtime.WithMeterProvider(mp)); err != nil {
		_ = mp.Shutdown(context.Background())
		_ = tp.Shutdown(context.Background())
		return nil, pkgerrors.Wrapf(err, "tracing: start runtime metrics collector")
	}
	return mp, nil
}

// applyCommonOpts 收集 gRPC/HTTP 两协议、trace/metric 两 signal 的导出器
// 连接选项共有的同构装配（#110 gRPC 侧先行，#182 泛化收编 HTTP 侧，消除
// otlphttp.go 两处手写的四段同构）：
//
//	WithEndpoint(endpoint) → [WithURLPath(urlPath)，仅 HTTP 侧注入] →
//	[WithInsecure，insecure 时] → [WithHeaders，headers 非空时]
//
// Option 构造器由调用方传入——各装配点的差异只剩「构造器属于哪条
// signal/哪个协议」。urlPath/withURLPath 是 HTTP 侧独有的一段（gRPC 拨号
// 目标无路径概念，传空串与 nil 跳过）；insecure 由调用方显式传入——两侧
// 来源不同（gRPC 取 Config.Insecure，HTTP 取解析后端点的 scheme 裁决，
// scheme 优先于 Config.Insecure），不能统一从 Config 读。
func applyCommonOpts[OPT any](
	endpoint, urlPath string,
	insecure bool,
	headers map[string]string,
	withEndpoint func(string) OPT,
	withURLPath func(string) OPT, // nil = 不注入 WithURLPath（gRPC 侧）
	withInsecure func() OPT,
	withHeaders func(map[string]string) OPT,
) []OPT {
	var opts []OPT
	opts = append(opts, withEndpoint(endpoint))
	if withURLPath != nil {
		opts = append(opts, withURLPath(urlPath))
	}
	if insecure {
		opts = append(opts, withInsecure())
	}
	if len(headers) > 0 {
		opts = append(opts, withHeaders(headers))
	}
	return opts
}

// buildSampler 将 SampleRate 转换为采样器。
// 0 < rate < 1.0 → ParentBased(TraceIDRatioBased(rate))，尊重上游采样决策；
// rate >= 1.0 或 == 0 → AlwaysSample（全量采样）。
// 负值/NaN 由 Init 的 validateSampleRate 拒绝（#59），不会走到这里；
// 本函数保持全定义域可用的纯映射。
func buildSampler(rate float64) sdktrace.Sampler {
	if rate > 0 && rate < 1.0 {
		return sdktrace.ParentBased(sdktrace.TraceIDRatioBased(rate))
	}
	return sdktrace.AlwaysSample()
}

// validateGRPCEndpoint 校验 gRPC 分支的 Endpoint 形态（#98、#133）。
//
// gRPC 导出器把 Endpoint 当拨号目标（host:port）解析，URL 形态解析不出可用
// 地址：Init 成功返回 provider 但一次都不拨号，span/metric 在后台导出重试里
// 无声耗尽（「服务正常但 APM 全黑」）。与 http 分支的端点校验、resolveProtocol
// 对未知协议的处置同一纪律：不合规输入报错，不静默断供；URL 形态端点请改设
// Protocol:"http"（OTLP/HTTP 分支原生接受 URL）。
//
// host:port 形态内同样拒绝三类污染（#133，与 HTTP 侧 #99/#123 同口径）：
//   - query（"host:port?token=X"）：gRPC 传输根本不消费 query——连接照建但
//     token 静默丢弃，鉴权头永远为空，401/403 重试耗尽数据全丢，而配置里的
//     token「明明配了」（#99 的故障模式在 gRPC 侧原样复现）；gRPC 鉴权走
//     metadata（Config.Headers），不是 query；
//   - 内嵌凭据（"user:pass@host:port"）：凭据进不了鉴权面，只会污染拨号
//     目标（零拨号、静默断供），且违反「URL 里的凭据会进访问日志」纪律
//     （HTTP 侧同形态显式拒绝并指向 Config.Headers）；
//   - 前后/内部空白：拨号目标被污染（"  host:4317  " 拨不出主机），Init 成功
//     但导出永远拨不通（零拨号）。端点形态里空白永远非法，宁可报错不静默
//     trim（静默 trim 会把「配置里写的是什么」与「实际拨的是什么」割裂开）。
//
// 错误不回显端点原值——污染串大概率内嵌凭据/令牌，不进日志与错误信息；
// 凭据/query 型文案经 endpoint.go 的共享构造器单源（#182），漂移面已收敛。
//
// 同步义务（#182，与 HTTP 侧互指）：HTTP 侧 parseOTLPHTTPEndpoint 的凭据/
// query/fragment 三道守卫（#99/#123，otlphttp.go 的 scheme 与无 scheme 两个
// 分支）与本函数的 query/凭据两道同型——错误文案经共享构造器单源，禁令域
// 两侧各自维护（HTTP 多 fragment、本侧多 whitespace）。新增污染形态或改
// 禁令域时两侧同步评估，勿单侧加禁。
func validateGRPCEndpoint(endpoint string) error {
	if strings.Contains(endpoint, "://") || strings.Contains(endpoint, "/") {
		return errors.New("tracing: gRPC Config.Endpoint must be \"host:port\" (e.g. \"otel-collector:4317\"); " +
			"URL-form endpoint must set Protocol: \"http\"")
	}
	if strings.Contains(endpoint, "?") {
		return errEndpointQuery(ProtocolGRPC)
	}
	if strings.Contains(endpoint, "@") {
		return errEndpointCredentials(ProtocolGRPC)
	}
	if strings.ContainsFunc(endpoint, unicode.IsSpace) {
		return errEndpointWhitespace()
	}
	return nil
}

// validateSampleRate 校验采样率配置（#59）。
// 负值与 NaN 是配置错误（YAML 类型写错/单位写错的高频产物），直接报错：
// 静默按全量采样会把配置笔误表现为「线上成本暴涨」而非「启动报错」，
// 与 resolveProtocol 对未知协议「报错不静默回落」的哲学一致。
// 0 不报错（零值缺省语义保持全量），但 Init 会打 WARN 点明「=全量采样」。
func validateSampleRate(rate float64) error {
	if math.IsNaN(rate) || rate < 0 {
		return pkgerrors.Newf("tracing: invalid SampleRate %v (want 0.0~1.0; 0 与 >=1.0 均为全量采样，负值/NaN 是配置错误)", rate)
	}
	return nil
}

// defaultPropagator 返回全局传播器组合。
//
// 缺省：**B3 + W3C Baggage + W3C TraceContext**（v0.7.0 起摘除 OpenTracing
// ——上游 propagators/ot 已宣告弃用、v1.48.0 为终版；#266 裁决单）。
//
// openTracing=true 时在 B3 之后插回 OpenTracing 互操作项 ⇒ 组合与顺序与
// v0.6.x 历史形态**逐位一致**（B3 → OT → Baggage → TraceContext）⇒ 多格式
// 并存时的解析优先级不变（Composite 逐个 Extract，后解析者覆盖前解析者）。
//
// ⚠️ 摘除的是**默认行为**（契约面 breaking，CHANGELOG 带 BREAKING 标注）：
// 与 OpenTracing 格式上游对接的服务须置 Config.OpenTracing=true——不置则
// `ot-tracer-*` 头不再被解析，表现为上游 span 关联**静默**断链（无报错）。
func defaultPropagator(openTracing bool) propagation.TextMapPropagator {
	props := make([]propagation.TextMapPropagator, 0, 4)
	props = append(props, b3prop.New())
	if openTracing {
		// propagators/ot（OpenTracing 桥）上游已宣告弃用（v1.48.0 为终版，
		// 仍可用；SA1019 在 import 行豁免）——只作为**显式开启**的过渡项存在，
		// 不再进入缺省传播面（#266）。
		props = append(props, otprop.OT{})
	}
	props = append(props, propagation.Baggage{}, propagation.TraceContext{})
	return propagation.NewCompositeTextMapPropagator(props...)
}

// newResource 构建带 service.name 的资源。
//
// resource.New 返回「部分资源 + error」形态：detect 每成功合并一个
// detector 就保留其结果，错误经 errors.Join 累积随 res 一起返回
// （ErrPartialResource 属正常返回路径）。因此 err != nil 时**优先使用
// 返回的 res**——已成功探测到的 host/process/env 属性不该整份丢弃
// （#169：静默回退到 resource.Default() 会让「明明配了
// OTEL_RESOURCE_ATTRIBUTES 却一个都不生效」在日志里零线索）；降级必须
// 可观察，故打一条带 err 的 WARN。仅当 res 为 nil（detect 理论不可达，
// 防御性兜底）才回退 resource.Default()，并尽力保留 service.name。
func newResource(cfg Config) *resource.Resource {
	res, err := resource.New(context.Background(),
		resource.WithHost(),
		resource.WithFromEnv(),
		resource.WithProcessPID(),
		resource.WithTelemetrySDK(),
		resource.WithAttributes(semconv.ServiceNameKey.String(cfg.ServiceName)),
	)
	if err != nil {
		// 降级可观察（#169）：部分资源仍可用，但探测不完整必须留痕。
		tlog.Warn("resource partially detected, keeping successfully detected attributes",
			logx.ErrKey, err, "service", cfg.ServiceName)
	}
	if res != nil {
		return res
	}
	// 理论不可达：resource.New 总返回非 nil res。防御性兜底保持旧行为。
	if merged, merr := resource.Merge(resource.Default(),
		resource.NewWithAttributes("", semconv.ServiceNameKey.String(cfg.ServiceName))); merr == nil {
		return merged
	}
	return resource.Default()
}

// providerImpl 是 Init 返回的 Provider 实现，持有全局态对应的两类 provider。
type providerImpl struct {
	tracerProvider *sdktrace.TracerProvider
	meterProvider  *metric.MeterProvider
	// shutdownOnce 保证 Shutdown 全 body 只执行一次（幂等护栏，硬规则「组件
	// Close 统一幂等」）：首次结果缓存于 shutdownErr，重复调用直接返回——
	// 二次进入不再触发 MeterProvider.Shutdown 的 "already shutdown" 类错误，
	// 文档许诺的「可安全忽略」由实现兜底而非转嫁给调用方。并发安全由
	// sync.Once + initMu（body 内部）双重承担：Once 保证单次执行，initMu
	// 串行化与 Init 安装序列的互斥（#121 判定依赖）。
	shutdownOnce sync.Once
	shutdownErr  error
}

// Shutdown 关闭并 flush tracing 与 metrics provider。
// TracerProvider.Shutdown 会 flush 批量 span 处理器并关闭 OTLP 导出器，重复调用幂等；
// MeterProvider.Shutdown 会 flush 周期读取器，重复调用返回 "already shutdown" 类错误。
// 因此被重复 Init 自动关闭的 provider，其原持有方再调用本方法时 tracer 面会收到
// already-shutdown 类错误，可安全忽略。
//
// #121 语义裁决（meter 面不再无条件关闭——全局位由 Init/全局注册策略管理）：
// 本 impl 已被后续 Init 顶掉（installed.Load() != p）且其 meterProvider 仍持有
// 全局 otel.GetMeterProvider() 位时——即 #52 语义下「后续 Init 未产出
// meterProvider（Endpoint 空 / DisableMetrics=true），旧 meter 继续持有全局位
// 导出」的活实例——本方法**跳过 meter 面的 Shutdown** 并打 Warn 留痕。此前
// 无条件关闭会制造「全局 MeterProvider 指向已 Shutdown 僵尸实例」的窗口：
// 全局指标静默全灭、零报错、不可恢复（打点全丢、周期读取器停摆），且恰是
// README 推荐的 `defer provider.Shutdown(ctx)` 写法触发的。当前持有方
// （installed.Load() == p）照常 Shutdown 以 flush——进程退出的 flush 契约
// 不变；meter 面已易主的被顶掉方照常 Shutdown（收 already-shutdown 类错误，
// 可安全忽略）。整个判定在 initMu 临界区内，与 Init 的「创建→Set*→Swap/
// 关前任」序列串行化：并发 Init 进行中调用 Shutdown 不会把即将继续持有
// 全局位的 meter 面关成僵尸。
func (p *providerImpl) Shutdown(ctx context.Context) error {
	p.shutdownOnce.Do(func() {
		p.shutdownErr = p.doShutdown(ctx)
	})
	return p.shutdownErr
}

// doShutdown 原 Shutdown 主体（仅由 shutdownOnce 调度一次；initMu 串行化
// 与 Init 安装序列的互斥）。
func (p *providerImpl) doShutdown(ctx context.Context) error {
	initMu.Lock()
	defer initMu.Unlock()

	var errs []error
	if p.tracerProvider != nil {
		if err := p.tracerProvider.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if p.meterProvider != nil && p.displacedMeterStillGlobal() {
		tlog.Warn("meter provider shutdown skipped: this provider was displaced by a later Init " +
			"but its MeterProvider still holds the global slot (global metrics stay alive, managed by Init)")
	} else if p.meterProvider != nil {
		if err := p.meterProvider.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// displacedMeterStillGlobal 判定 meter 面是否「已被顶掉但仍持有全局位」（#121）。
// 当前持有方（installed.Load() == p）恒 false——正常退出路径必须照常 flush。
// 调用方须持有 initMu（Init 的安装序列与 otel 全局位读写由此串行化）。
func (p *providerImpl) displacedMeterStillGlobal() bool {
	if installed.Load() == p {
		return false
	}
	return otel.GetMeterProvider() == p.meterProvider
}
