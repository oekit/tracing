package tracing

import (
	"context"
	"errors"
	"math"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oekit/logx"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"
)

// TestInit_BasicSetup 验证 Init 在提供有效配置时不 panic 且返回非 nil provider。
// 使用本地无效 endpoint，验证初始化逻辑（不实际连接 collector）。
// 注意：Shutdown flush 会触发对 endpoint 的导出重试（约 10s 超时），-short 下跳过。
func TestInit_BasicSetup(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping exporter test in -short mode: shutdown flush may attempt network")
	}
	cfg := Config{
		ServiceName: "test-svc",
		Endpoint:    "localhost:4317",
		Insecure:    true,
	}
	p, err := Init(cfg)
	if err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	if p == nil {
		t.Fatal("Init() returned nil provider")
	}
	// 清理：Shutdown 不应 panic（即使未真正连接）
	_ = p.Shutdown(context.Background())
}

// TestInit_FullSampling 验证 SampleRate=1.0（全量）时不会因 < 1.0 守卫被跳过。
// 此前 SampleRate==1.0 会被 > 0 && < 1.0 条件排除，验证它能正常初始化。
func TestInit_FullSampling(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping exporter test in -short mode: shutdown flush may attempt network")
	}
	cfg := Config{
		ServiceName: "test-svc",
		Endpoint:    "localhost:4317",
		Insecure:    true,
		SampleRate:  1.0,
	}
	p, err := Init(cfg)
	if err != nil {
		t.Fatalf("Init() with SampleRate=1.0 error: %v", err)
	}
	if p == nil {
		t.Fatal("Init() returned nil provider")
	}
	_ = p.Shutdown(context.Background())
}

// TestInit_PartialSampling 验证 0 < SampleRate < 1.0 时启用 TraceIDRatioBased 采样器。
func TestInit_PartialSampling(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping exporter test in -short mode: shutdown flush may attempt network")
	}
	cfg := Config{
		ServiceName: "test-svc",
		Endpoint:    "localhost:4317",
		Insecure:    true,
		SampleRate:  0.5,
	}
	p, err := Init(cfg)
	if err != nil {
		t.Fatalf("Init() with SampleRate=0.5 error: %v", err)
	}
	if p == nil {
		t.Fatal("Init() returned nil provider")
	}
	_ = p.Shutdown(context.Background())
}

// TestInit_EmptyEndpoint_NoExporter 验证 Endpoint 为空时 Init 返回可用 provider
// 且不创建任何 OTLP 导出器（不发起网络连接，因此无需 -short 守卫）。
func TestInit_EmptyEndpoint_NoExporter(t *testing.T) {
	p, err := Init(Config{ServiceName: "test-svc"})
	if err != nil {
		t.Fatalf("Init() with empty endpoint error: %v", err)
	}
	if p == nil {
		t.Fatal("Init() returned nil provider")
	}
	impl, ok := p.(*providerImpl)
	if !ok {
		t.Fatalf("Init() returned unexpected provider type %T", p)
	}
	if impl.tracerProvider == nil {
		t.Error("expected non-nil tracer provider with empty endpoint")
	}
	if impl.meterProvider != nil {
		t.Error("empty endpoint must not create a meter provider (no exporter, no network)")
	}
	_ = p.Shutdown(context.Background())
}

// TestInit_SetsGlobalPropagator 验证 Init 安装了可解析 W3C traceparent 的全局传播器
// （缺省组合 = B3 + Baggage + TraceContext，此处以 TraceContext 作代表断言）。
func TestInit_SetsGlobalPropagator(t *testing.T) {
	p, err := Init(Config{ServiceName: "test-svc"})
	if err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	defer func() { _ = p.Shutdown(context.Background()) }()

	carrier := propagation.MapCarrier{
		"traceparent": "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01",
	}
	ctx := otel.GetTextMapPropagator().Extract(context.Background(), carrier)
	sc := trace.SpanContextFromContext(ctx)
	if !sc.IsValid() {
		t.Fatal("expected global propagator to extract a valid span context from traceparent")
	}
	if got := sc.TraceID().String(); got != "0af7651916cd43dd8448eb211c80319c" {
		t.Errorf("extracted trace id = %q, want %q", got, "0af7651916cd43dd8448eb211c80319c")
	}
}

// TestDefaultPropagator_OmitsOTHeaders 验证缺省组合**不含** ot-tracer-*
// 互操作项：上游 propagators/ot 已宣告弃用（v1.48.0 为终版）并已移除依赖，
// 传播面固定为 B3 + Baggage + TraceContext ⇒ `ot-tracer-*` 头不再被解析。
//
// 断言同时守住「摘除面」与「未误伤面」：W3C traceparent 与 B3 仍要能解析。
func TestDefaultPropagator_OmitsOTHeaders(t *testing.T) {
	p := defaultPropagator()

	// 摘除面：ot-tracer-* 头不再产出有效 span context
	otCarrier := propagation.MapCarrier{
		"ot-tracer-traceid": "0af7651916cd43dd",
		"ot-tracer-spanid":  "b7ad6b7169203331",
		"ot-tracer-sampled": "true",
	}
	sc := trace.SpanContextFromContext(p.Extract(context.Background(), otCarrier))
	if sc.IsValid() {
		t.Error("default propagator must not extract ot-tracer-* headers (#266)")
	}

	// 未误伤面：W3C traceparent 仍可解析
	w3cCarrier := propagation.MapCarrier{
		"traceparent": "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01",
	}
	sc = trace.SpanContextFromContext(p.Extract(context.Background(), w3cCarrier))
	if !sc.IsValid() {
		t.Fatal("default propagator must still extract W3C traceparent")
	}
	if got := sc.TraceID().String(); got != "0af7651916cd43dd8448eb211c80319c" {
		t.Errorf("extracted trace id = %q, want %q", got, "0af7651916cd43dd8448eb211c80319c")
	}

	// 未误伤面：B3 仍可解析
	b3Carrier := propagation.MapCarrier{
		"x-b3-traceid": "0af7651916cd43dd8448eb211c80319c",
		"x-b3-spanid":  "b7ad6b7169203331",
	}
	sc = trace.SpanContextFromContext(p.Extract(context.Background(), b3Carrier))
	if !sc.IsValid() {
		t.Fatal("default propagator must still extract B3 headers")
	}

	// 组合面：传播器自己宣告的头里不含 ot-tracer-*
	for _, f := range p.Fields() {
		if strings.HasPrefix(f, "ot-tracer-") {
			t.Errorf("default propagator declares ot-tracer-* field %q (#266)", f)
		}
	}
}

// TestInit_ReInitShutsDownPrevious 验证重复 Init 不会泄漏：第二次 Init 会
// 自动关闭第一个 provider；原持有方对已被替换 provider 的重复 Shutdown
// 不应 panic（返回 already-shutdown 类错误，可安全忽略）。
func TestInit_ReInitShutsDownPrevious(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping exporter test in -short mode: shutdown flush may attempt network")
	}
	p1, err := Init(Config{ServiceName: "svc-a", Endpoint: "localhost:4317", Insecure: true})
	if err != nil {
		t.Fatalf("first Init() error: %v", err)
	}
	p2, err := Init(Config{ServiceName: "svc-b", Endpoint: "localhost:4317", Insecure: true})
	if err != nil {
		t.Fatalf("second Init() error: %v", err)
	}
	// p1 已被第二次 Init 自动关闭；重复 Shutdown 允许返回错误，但必须快速返回且不 panic
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = p1.Shutdown(ctx)
	_ = p2.Shutdown(ctx)
}

// TestBuildSampler 验证采样率到采样器的映射：
// 0 < rate < 1.0 → ParentBased(TraceIDRatioBased)；rate <= 0 或 >= 1.0 → 全量。
func TestBuildSampler(t *testing.T) {
	cases := []struct {
		name string
		rate float64
		want sdktrace.Sampler
	}{
		{"zero means full sampling", 0, sdktrace.AlwaysSample()},
		{"negative means full sampling", -0.5, sdktrace.AlwaysSample()},
		{"one means full sampling", 1.0, sdktrace.AlwaysSample()},
		{"partial is parent based ratio", 0.5, sdktrace.ParentBased(sdktrace.TraceIDRatioBased(0.5))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := buildSampler(tc.rate)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("buildSampler(%v) = %#v, want %#v", tc.rate, got, tc.want)
			}
		})
	}
}

// TestNewResource_ServiceName 验证 resource 携带 service.name 属性。
func TestNewResource_ServiceName(t *testing.T) {
	res := newResource(Config{ServiceName: "svc-x"})
	v, ok := res.Set().Value(attribute.Key("service.name"))
	if !ok {
		t.Fatal("resource missing service.name attribute")
	}
	if v.AsString() != "svc-x" {
		t.Errorf("service.name = %q, want %q", v.AsString(), "svc-x")
	}
	if _, ok := res.Set().Value(semconv.ServiceNameKey); !ok {
		t.Error("semconv ServiceNameKey lookup failed")
	}
}

// TestNewResource_PartialDetectKeepsAttrsAndWarns 钉住 #169：resource.New
// 返回「部分资源 + error」形态（ErrPartialResource 属正常返回路径，detect
// 每成功合并一个 detector 就保留其结果）。探测出错时必须**保留**已成功
// 探测的属性并打 WARN 留痕——此前 `err == nil` 才用 res，任一 detector
// 报错即整份丢弃回退 resource.Default()，「配了 OTEL_RESOURCE_ATTRIBUTES
// 却一个都不生效」在日志里零线索，与本仓「降级必须可观察」的纪律相悖。
func TestNewResource_PartialDetectKeepsAttrsAndWarns(t *testing.T) {
	cap := &warnCapture{}
	orig := logx.Default()
	logx.SetDefault(cap)
	t.Cleanup(func() { logx.SetDefault(orig) })

	// 轻度格式问题（#169 的典型触发面）：一个 pair 缺 "=" ⇒ env detector
	// 报 ErrPartialResource，但同变量里的有效 pair 已进部分资源。
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "deployment.environment=prod,missing-equals")

	res := newResource(Config{ServiceName: "svc-partial"})

	if dv, ok := res.Set().Value(attribute.Key("deployment.environment")); !ok || dv.AsString() != "prod" {
		t.Errorf("deployment.environment = %v (ok=%v), want \"prod\" kept from the partial resource (#169)", dv, ok)
	}
	if sv, ok := res.Set().Value(attribute.Key("service.name")); !ok || sv.AsString() != "svc-partial" {
		t.Errorf("service.name = %v (ok=%v), want \"svc-partial\"", sv, ok)
	}

	cap.mu.Lock()
	warns := append([]string(nil), cap.warns...)
	cap.mu.Unlock()
	for _, w := range warns {
		if strings.Contains(w, "resource partially detected") {
			return
		}
	}
	t.Fatalf("partial resource detection must emit a WARN (降级必须可观察), got warns: %v", warns)
}

// ⭐ DisableMetrics：collector 侧**没有 metrics 管线**时的止噪开关。
//
// 判据面 = **全局 MeterProvider 有没有被替换**：关掉时不建 OTLP metrics 导出器、
// 不启动 Go runtime 指标采集 ⇒ 全局保持调用方原样（noop 或既有 provider）。
func TestInit_DisableMetrics_KeepsGlobalMeterProvider(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping exporter test in -short mode: shutdown flush may attempt network")
	}
	// 隔离「首次 DisableMetrics」场景：前序测试可能遗留 lastMeterProvider
	// （那是 re-Init OFF 场景，会主动收掉旧 mp 并置 noop）。
	oldLast := lastMeterProvider.Swap(nil)
	oldGlobal := otel.GetMeterProvider()
	t.Cleanup(func() {
		lastMeterProvider.Store(oldLast)
		if otel.GetMeterProvider() != oldGlobal {
			otel.SetMeterProvider(oldGlobal)
		}
	})
	before := otel.GetMeterProvider()

	p, err := Init(Config{
		ServiceName:    "test-svc",
		Endpoint:       "localhost:4317",
		Insecure:       true,
		DisableMetrics: true,
	})
	if err != nil {
		t.Fatalf("Init() with DisableMetrics error: %v", err)
	}
	if p == nil {
		t.Fatal("Init() returned nil provider")
	}
	if got := otel.GetMeterProvider(); got != before {
		t.Fatalf("DisableMetrics=true 仍替换了全局 MeterProvider：%T != %T", got, before)
	}
	_ = p.Shutdown(context.Background())
}

// ⭐ 反向判据（防「开关写反」）：默认（不设 DisableMetrics）**必须**导出 metrics
// ⇒ 全局 MeterProvider 被替换成导出的 provider。
// ⭐ 这条同时守住「新增字段不改既有调用方行为面」这条纪律。
func TestInit_DefaultExportsMetrics(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping exporter test in -short mode: shutdown flush may attempt network")
	}
	before := otel.GetMeterProvider()

	p, err := Init(Config{
		ServiceName: "test-svc",
		Endpoint:    "localhost:4317",
		Insecure:    true,
	})
	if err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	if p == nil {
		t.Fatal("Init() returned nil provider")
	}
	if got := otel.GetMeterProvider(); got == before {
		t.Fatal("默认行为未导出 metrics（全局 MeterProvider 未被替换）——既有调用方行为面被改了")
	}
	_ = p.Shutdown(context.Background())
}

// TestInit_ReInitEmptyEndpoint_StopsOldMeter 钉住 re-Init OFF 新语义：第一次
// Init(Endpoint!="") 安装全局 MeterProvider 后，第二次 Init(Endpoint=="")
// 必须关闭旧 MeterProvider（旧周期读取器/runtime collector 停止幽灵导出）
// 并把全局位换为 noop；原持有方 Shutdown 收敛成功、不抛 already-shutdown，
// 全局也不再指向旧的已 Shutdown 僵尸（旧 #52/#58「旧 meter 继续持全局位」
// 语义已被「真正停止旧导出」替代）。
func TestInit_ReInitEmptyEndpoint_StopsOldMeter(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping exporter test in -short mode: shutdown flush may attempt network")
	}
	before := otel.GetMeterProvider()

	p1, err := Init(Config{ServiceName: "svc-a", Endpoint: "localhost:4317", Insecure: true})
	if err != nil {
		t.Fatalf("first Init() error: %v", err)
	}
	mp1 := otel.GetMeterProvider()
	if mp1 == before {
		t.Fatal("first Init did not install a global MeterProvider")
	}

	// Endpoint 从非空改为空（测试/本地模式切换）
	p2, err := Init(Config{ServiceName: "svc-b"})
	if err != nil {
		t.Fatalf("second Init() error: %v", err)
	}

	// 全局 MeterProvider 已换为 noop，不再指向旧实例
	gotMP := otel.GetMeterProvider()
	if gotMP == mp1 {
		t.Fatal("re-Init with empty Endpoint left old MeterProvider as global (ghost export)")
	}
	if _, ok := gotMP.(noop.MeterProvider); !ok {
		t.Fatalf("global MeterProvider after re-Init OFF = %T, want noop.MeterProvider", gotMP)
	}

	// 旧 MeterProvider 已被真正关闭（重复 Shutdown 立即返回 ErrReaderShutdown）
	impl1, ok := p1.(*providerImpl)
	if !ok || impl1.meterProvider == nil {
		t.Fatalf("first provider has no meter provider: %T", p1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := impl1.meterProvider.Shutdown(ctx); !errors.Is(err, metric.ErrReaderShutdown) {
		t.Fatalf("old MeterProvider was not stopped by re-Init OFF: err=%v, want ErrReaderShutdown", err)
	}
	// 原持有方 Shutdown 收敛成功（already-shutdown 结果归一）
	if err := p1.Shutdown(context.Background()); err != nil {
		t.Fatalf("p1.Shutdown after re-Init OFF should converge success, got: %v", err)
	}
	if got := otel.GetMeterProvider(); got != gotMP {
		t.Fatalf("holder Shutdown replaced global MeterProvider: %T != %T", got, gotMP)
	}

	// 清理：第二个 provider 是本地 provider，关闭无网络副作用
	_ = p2.Shutdown(context.Background())
}

// TestInit_NegativeSampleRateRejected 钉住 #59：负采样率是配置错误，
// 直接报错而非静默全量——静默会把「采样率写错」表现为「线上成本暴涨」。
// 校验先于任何全局副作用，无网络动作，不需要 -short 守卫。
func TestInit_NegativeSampleRateRejected(t *testing.T) {
	_, err := Init(Config{ServiceName: "svc", SampleRate: -0.1})
	if err == nil {
		t.Fatal("Init with negative SampleRate must return an error")
	}
	if !strings.Contains(err.Error(), "SampleRate") {
		t.Errorf("error should mention SampleRate, got: %v", err)
	}
}

// TestInit_NaNSampleRateRejected NaN 同负值：配置错误报错（YAML 类型写错的
// 高频产物），不静默全量。
func TestInit_NaNSampleRateRejected(t *testing.T) {
	if _, err := Init(Config{ServiceName: "svc", SampleRate: math.NaN()}); err == nil {
		t.Fatal("Init with NaN SampleRate must return an error")
	}
}

// TestInit_EmptyServiceName_FailFast 钉住 #168：ServiceName 必填——空串会以
// 「最后一个 detector」身份按 otel Merge 契约（b 覆盖 a，即使值为空）压过
// OTEL_RESOURCE_ATTRIBUTES 与 resource.Default 的 unknown_service，全部
// span/metric 按空服务名聚合且零报错。校验先于任何全局副作用，无网络动作。
func TestInit_EmptyServiceName_FailFast(t *testing.T) {
	// 环境变量里配了 service.name 也不能让空 Config 溜过去：这正是 #168 的
	// 反面——此前空值会把这里的 env-svc 静默压掉，现在空值本身直接报错。
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "service.name=env-svc")

	before := installed.Load()
	_, err := Init(Config{Endpoint: "localhost:4317", Insecure: true})
	if err == nil {
		t.Fatal("Init with empty ServiceName must return an error (#168)")
	}
	if !strings.Contains(err.Error(), "ServiceName") {
		t.Errorf("error should mention ServiceName, got: %v", err)
	}
	if installed.Load() != before {
		t.Fatal("empty ServiceName must fail before any global side effect (no provider installed)")
	}

	// 对照：非空 ServiceName 正常 Init（Endpoint 空 = 本地 provider，零网络）。
	p, err := Init(Config{ServiceName: "cfg-svc"})
	if err != nil {
		t.Fatalf("Init with non-empty ServiceName error: %v", err)
	}
	if p == nil {
		t.Fatal("Init returned nil provider")
	}
	_ = p.Shutdown(context.Background())
}

// TestNewResource_ServiceNameOverridesEnv 钉住 #168 的优先级对照面：非空
// Config.ServiceName 排在 detector 链最后，按 Merge 契约覆盖
// OTEL_RESOURCE_ATTRIBUTES 里的 service.name——这正是空值危害的另一面
// （空值同样会覆盖，Init 已 fail-fast 挡住）；非空面保持 Config 优先，
// env 的其余属性照常合并进来。
func TestNewResource_ServiceNameOverridesEnv(t *testing.T) {
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "service.name=env-svc,deployment.environment=prod")

	res := newResource(Config{ServiceName: "cfg-svc"})
	v, ok := res.Set().Value(attribute.Key("service.name"))
	if !ok {
		t.Fatal("resource missing service.name attribute")
	}
	if v.AsString() != "cfg-svc" {
		t.Errorf("service.name = %q, want %q (Config.ServiceName must win over OTEL_RESOURCE_ATTRIBUTES)", v.AsString(), "cfg-svc")
	}
	dv, ok := res.Set().Value(attribute.Key("deployment.environment"))
	if !ok || dv.AsString() != "prod" {
		t.Errorf("deployment.environment = %v (ok=%v), want \"prod\" merged from OTEL_RESOURCE_ATTRIBUTES", dv, ok)
	}
}

// warnCapture 捕获 Warn 事件的记录型 Logger（其余方法经嵌入接口兜底，
// 测试保证不会触达）。
type warnCapture struct {
	logx.Logger
	mu    sync.Mutex
	warns []string
}

func (w *warnCapture) Warn(msg string, _ ...any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.warns = append(w.warns, msg)
}

func (w *warnCapture) WithAttrs(_ ...logx.Attr) logx.Logger { return w }

// TestInit_ZeroSampleRate_WarnsAndSucceeds 钉住 #59 的 0 值语义：
// SampleRate=0（含零值缺省）不报错、按全量采样，但必须打 WARN 点明
// 「=全量采样」——运维把采样率写成 0 常是想要「不采样」或「用默认」，
// 静默全量在高 QPS 服务上成本陡增且无线索。
func TestInit_ZeroSampleRate_WarnsAndSucceeds(t *testing.T) {
	cap := &warnCapture{}
	orig := logx.Default()
	logx.SetDefault(cap)
	t.Cleanup(func() { logx.SetDefault(orig) })

	p, err := Init(Config{ServiceName: "svc-zero", SampleRate: 0})
	if err != nil {
		t.Fatalf("SampleRate=0 must not error, got: %v", err)
	}
	if p == nil {
		t.Fatal("Init() returned nil provider")
	}

	cap.mu.Lock()
	warns := len(cap.warns)
	cap.mu.Unlock()
	if warns == 0 {
		t.Fatal("SampleRate=0 must emit a WARN explaining it means full sampling")
	}
	_ = p.Shutdown(context.Background())
}

// TestInit_ReInit_OrphanedInstrumentationStopsExporting 钉住 #170：re-Init
// 关闭旧 TracerProvider 后，构造期固化了 tracer 的 instrumentation
// （gormotel.NewPlugin 在构造期 otel.GetTracerProvider().Tracer(...)）的
// span 静默不再导出——SDK 不报错、本包此前零日志。用 sdktrace 内存
// exporter 把孤儿行为钉死：re-Init 前同一 tracer 正常导出、之后不再到达
// exporter；从新全局重建后恢复正常导出；re-Init 必须打 WARN 点名风险。
func TestInit_ReInit_OrphanedInstrumentationStopsExporting(t *testing.T) {
	cap := &warnCapture{}
	orig := logx.Default()
	logx.SetDefault(cap)
	t.Cleanup(func() { logx.SetDefault(orig) })

	// 第一次 Init（Endpoint 空 = 本地 provider，零网络；SampleRate=1 不打
	// SampleRate WARN，避免污染本测试的 WARN 判据）。
	p1, err := Init(Config{ServiceName: "svc-orphan-a", SampleRate: 1})
	if err != nil {
		t.Fatalf("first Init() error: %v", err)
	}
	tp1 := p1.(*providerImpl).tracerProvider

	// 给旧 provider 挂内存 exporter（SimpleSpanProcessor 同步导出，判据确定）。
	exp1 := tracetest.NewInMemoryExporter()
	tp1.RegisterSpanProcessor(sdktrace.NewSimpleSpanProcessor(exp1))

	// 构造期固化 tracer——复刻 gormotel.NewPlugin 的取 tracer 方式。
	cached := otel.GetTracerProvider().Tracer("orphan-test")

	_, span := cached.Start(context.Background(), "before-reinit")
	span.End()
	if n := len(exp1.GetSpans()); n != 1 {
		t.Fatalf("before re-Init: exported %d spans, want 1", n)
	}

	// 第二次 Init ⇒ 旧 provider 被 Shutdown（其 span 处理器/导出器关停）。
	p2, err := Init(Config{ServiceName: "svc-orphan-b", SampleRate: 1})
	if err != nil {
		t.Fatalf("second Init() error: %v", err)
	}
	defer func() { _ = p2.Shutdown(context.Background()) }()

	// 孤儿面：同一 cached tracer 的 span 仍能创建（SDK 不报错），但不再导出。
	_, span = cached.Start(context.Background(), "after-reinit")
	span.End()
	if n := len(exp1.GetSpans()); n != 0 {
		t.Fatalf("cached tracer spans must stop exporting after re-Init (#170), got %d spans", n)
	}

	// 对照面：从新全局构造的 instrumentation 正常导出（重建即可恢复）。
	tp2 := p2.(*providerImpl).tracerProvider
	exp2 := tracetest.NewInMemoryExporter()
	tp2.RegisterSpanProcessor(sdktrace.NewSimpleSpanProcessor(exp2))
	_, span = otel.GetTracerProvider().Tracer("orphan-test").Start(context.Background(), "rebuilt")
	span.End()
	if n := len(exp2.GetSpans()); n != 1 {
		t.Fatalf("rebuilt instrumentation exported %d spans, want 1", n)
	}

	// re-Init 必须打 WARN 点名「构造期固化的 instrumentation 必须重建」。
	cap.mu.Lock()
	defer cap.mu.Unlock()
	for _, w := range cap.warns {
		if strings.Contains(w, "re-Init") && strings.Contains(w, "rebuild") {
			return
		}
	}
	t.Fatalf("re-Init must WARN about orphaned instrumentation (#170), got warns: %v", cap.warns)
}

// TestValidateSampleRate 单元钉住校验函数的边界。
func TestValidateSampleRate(t *testing.T) {
	for _, rate := range []float64{0, 0.5, 1, 1.5} {
		if err := validateSampleRate(rate); err != nil {
			t.Errorf("validateSampleRate(%v) = %v, want nil", rate, err)
		}
	}
	for _, rate := range []float64{-0.001, -1, math.NaN(), math.Inf(-1)} {
		if err := validateSampleRate(rate); err == nil {
			t.Errorf("validateSampleRate(%v) = nil, want error", rate)
		}
	}
}

// TestInit_ReInitOnOffOn_StopsOldMeterAtOff 钉住 re-Init「metrics
// on→off→on」序列的新语义：off 的 Init 当场关闭第一个 on 的 MeterProvider
// 并把全局位换 noop、清空 lastMeterProvider 追踪位（旧 #52 语义保留旧 mp
// 继续持全局位导出，已废弃——那正是幽灵指标来源）；第二个 on 再装新 mp。
//
// 判据两半：
//  1. off 之后——全局不再是旧 mp（为 noop）、lastMeterProvider 已清空、
//     旧 mp 已是已 Shutdown 态（重复 Shutdown 立即返回 ErrReaderShutdown）；
//  2. 第二个 on 之后——全局与 lastMeterProvider 都指向第三个 impl。
func TestInit_ReInitOnOffOn_StopsOldMeterAtOff(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping exporter test in -short mode: shutdown flush may attempt network")
	}
	pa, err := Init(Config{ServiceName: "svc-a", Endpoint: "localhost:4317", Insecure: true}) // ON
	if err != nil {
		t.Fatalf("first Init() error: %v", err)
	}
	implA, ok := pa.(*providerImpl)
	if !ok || implA.meterProvider == nil {
		t.Fatalf("first provider has no meter provider: %T", pa)
	}
	ma := otel.GetMeterProvider()

	// OFF：DisableMetrics ⇒ 立刻关闭旧 mp + 全局换 noop + 清追踪位
	pb, err := Init(Config{ServiceName: "svc-b", Endpoint: "localhost:4317", Insecure: true, DisableMetrics: true})
	if err != nil {
		t.Fatalf("second Init() error: %v", err)
	}
	gotOff := otel.GetMeterProvider()
	if gotOff == ma {
		t.Fatal("re-Init OFF left old MeterProvider as global (ghost export)")
	}
	if _, ok := gotOff.(noop.MeterProvider); !ok {
		t.Fatalf("global MeterProvider after OFF = %T, want noop.MeterProvider", gotOff)
	}
	if lastMeterProvider.Load() != nil {
		t.Fatal("OFF 那步关闭旧 mp 后应清空 lastMeterProvider 追踪位")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err2 := implA.meterProvider.Shutdown(ctx); !errors.Is(err2, metric.ErrReaderShutdown) {
		t.Fatalf("OFF 那步必须立即关闭旧 meterProvider（不再幽灵导出）: err=%v, want ErrReaderShutdown", err2)
	}

	// ON again：新 mp 替换全局并记录追踪位
	pc, err := Init(Config{ServiceName: "svc-c", Endpoint: "localhost:4317", Insecure: true})
	if err != nil {
		t.Fatalf("third Init() error: %v", err)
	}
	defer func() { _ = pc.Shutdown(context.Background()) }()
	_ = pb.Shutdown(context.Background())
	if lastMeterProvider.Load() != pc.(*providerImpl) {
		t.Fatal("第二个 on 之后 lastMeterProvider 应指向最新产出 meterProvider 的 impl")
	}
	if got := otel.GetMeterProvider(); got != pc.(*providerImpl).meterProvider {
		t.Fatalf("第二个 on 之后全局 MeterProvider 应指向 pc 的 mp: %T != %T", got, pc.(*providerImpl).meterProvider)
	}
	// 老持有方 Shutdown 收敛成功（不抛 already-shutdown）
	if err := pa.Shutdown(context.Background()); err != nil {
		t.Fatalf("pa.Shutdown should converge success, got: %v", err)
	}
}

// TestInit_GRPCRejectsURLEndpoint 钉住 #98：gRPC 分支必须校验 Endpoint 形态。
// URL 形态端点（照抄 OTEL_EXPORTER_OTLP_ENDPOINT 的 URL 格式、grpc/http 两协议
// 共用一份 Endpoint 配置）此前被原样交给导出器：Init 成功返回 provider，但
// grpc 拨号目标解析不出可用地址、一次都不连——span/metric 在后台导出重试里
// 无声耗尽，表现是「服务正常但 APM 全黑」。与 http 分支同一纪律：不合规输入
// 报错，不静默断供。
func TestInit_GRPCRejectsURLEndpoint(t *testing.T) {
	cases := []struct{ name, endpoint string }{
		{"url with http scheme", "http://127.0.0.1:4317"},
		{"url with https scheme", "https://otel-collector:4317"},
		{"url with path", "http://127.0.0.1:4317/v1/traces"},
		{"host port with path", "otel-collector:4317/v1/traces"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, err := Init(Config{ServiceName: "svc", Endpoint: tc.endpoint, SampleRate: 1})
			if err == nil {
				_ = p.Shutdown(context.Background())
				t.Fatalf("Init() with gRPC endpoint %q error = nil, want error（URL 形态端点 Init 成功却一次都不拨号）", tc.endpoint)
			}
			if !strings.Contains(err.Error(), "host:port") {
				t.Errorf("error should name the expected host:port form, got: %v", err)
			}
			if !strings.Contains(err.Error(), ProtocolHTTP) {
				t.Errorf("error should point URL-form endpoints at Protocol %q, got: %v", ProtocolHTTP, err)
			}
		})
	}
}

// TestInit_ConcurrentInit_NoZombieGlobalProvider 钉住 #100：并发 Init 的
// 「装全局（Set*）→ Swap/关前任」两步序列在无互斥时可交错成
// A.Set → B.Set → B.Swap → A.Swap——A 的 Swap 拿到 pB 并将其 Shutdown，
// 而全局位最后由 B.Set 写为 pB ⇒ 全局 TracerProvider 指向已 Shutdown 僵尸，
// 之后所有业务 span 不再记录（IsRecording=false）且零报错。与 #50/#52/#58/#68
// 的串行关闭不对称不同，本条根因是 Init 无互斥，修法是包级互斥把整个
// 「创建→Set*→Swap/关前任」序列圈进临界区。
//
// 判据复用 issue #100 探针：N 协程并发 Init，每轮后断言全局 tracer 的新
// span 仍 IsRecording。修复前为竞态复现（概率性命中，红输出见 PR 正文）；
// 修复后互斥串行化 ⇒ 判据恒成立（确定性绿）。
func TestInit_ConcurrentInit_NoZombieGlobalProvider(t *testing.T) {
	const goroutines = 8
	rounds := 4000
	if testing.Short() {
		rounds = 100
	}
	for round := range rounds {
		start := make(chan struct{})
		var wg sync.WaitGroup
		for range goroutines {
			wg.Go(func() {
				<-start
				p, ierr := Init(Config{ServiceName: "concurrent-svc", SampleRate: 1})
				if ierr != nil {
					t.Errorf("concurrent Init() error: %v", ierr)
					return
				}
				// 不在此处 Shutdown：落选 provider 由 Swap 链自动关闭，
				// 当前全局 provider 必须保持活体供下方判据。
				_ = p
			})
		}
		close(start)
		wg.Wait()

		_, span := otel.Tracer("probe").Start(context.Background(), "probe")
		recording := span.IsRecording()
		span.End()
		if !recording {
			t.Fatalf("round %d: 并发 Init 后全局 TracerProvider 是已 Shutdown 僵尸（业务 span 静默全丢）", round)
		}
	}
}

// TestValidateGRPCEndpoint 单元钉住 gRPC 端点形态校验（#98）：合规 host:port
// 放行；URL 形态（含 "://" 或 "/"）必须报错——URL 端点走 Protocol:"http"。
func TestValidateGRPCEndpoint(t *testing.T) {
	for _, ok := range []string{"localhost:4317", "otel-collector:4317", "127.0.0.1:4317", "[::1]:4317"} {
		if err := validateGRPCEndpoint(ok); err != nil {
			t.Errorf("validateGRPCEndpoint(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"http://127.0.0.1:4317", "https://otel-collector:4317", "otel-collector:4317/v1/traces", "otel-collector:4317/"} {
		if err := validateGRPCEndpoint(bad); err == nil {
			t.Errorf("validateGRPCEndpoint(%q) = nil, want error", bad)
		}
	}
}

// TestValidateGRPCEndpoint_PollutionForms 钉住 #133：host:port 形态内的三类
// 污染此前全部放行——
//   - query（"host:port?token=X"）：gRPC 传输不消费 query，token 静默丢弃
//     （连接照建、鉴权头恒空，#99 故障模式在 gRPC 侧复现）；
//   - 内嵌凭据（"user:pass@host:port"）：零拨号且违反「URL 凭据进访问日志」
//     纪律（HTTP 侧同形态显式拒绝）；
//   - 前后/内部空白：拨号目标被污染，Init 成功但导出永远拨不通。
//
// 修复后三类必须显式报错并指向 Config.Headers（与 HTTP 侧 #99/#123 文案同
// 口径），且错误不回显端点原值（污染串大概率内嵌凭据/令牌）。
func TestValidateGRPCEndpoint_PollutionForms(t *testing.T) {
	cases := []struct {
		name        string
		target      string
		secret      string
		wantMsg     string
		wantHeaders bool // 凭据/query 类指向 Config.Headers；空白类的修复是 trim
	}{
		{
			name:        "query token is rejected",
			target:      "127.0.0.1:4317?token=SECRET-TOKEN",
			secret:      "SECRET-TOKEN",
			wantMsg:     "must not carry query parameters",
			wantHeaders: true,
		},
		{
			name:        "fragment is rejected",
			target:      "collector:4317#SECRET-TOKEN",
			secret:      "SECRET-TOKEN",
			wantMsg:     "must not carry a fragment",
			wantHeaders: true,
		},
		{
			name:        "embedded credentials are rejected",
			target:      "otel-user:S3cret-Pass@127.0.0.1:4317",
			secret:      "S3cret-Pass",
			wantMsg:     "must not embed credentials",
			wantHeaders: true,
		},
		{
			name:    "leading/trailing whitespace is rejected",
			target:  "  127.0.0.1:4317  ",
			secret:  "  127.0.0.1:4317  ",
			wantMsg: "without whitespace",
		},
		{
			name:    "internal whitespace is rejected",
			target:  "host name:4317",
			secret:  "host name:4317",
			wantMsg: "without whitespace",
		},
		{
			name:    "tab/newline padding is rejected",
			target:  "\t127.0.0.1:4317\n",
			secret:  "127.0.0.1:4317",
			wantMsg: "without whitespace",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateGRPCEndpoint(tc.target)
			if err == nil {
				t.Fatalf("validateGRPCEndpoint(%q) = nil, want error（#133：污染形态静默放行 ⇒ token 丢弃/零拨号）", tc.target)
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("error should mention %q, got: %v", tc.wantMsg, err)
			}
			if tc.wantHeaders && !strings.Contains(err.Error(), "Config.Headers") {
				t.Errorf("error should point at Config.Headers (gRPC auth is metadata, not query/URL), got: %v", err)
			}
			if strings.Contains(err.Error(), tc.secret) {
				t.Errorf("error leaks endpoint content %q: %v", tc.secret, err)
			}
		})
	}
	// 对照组：纯 host:port 不受守卫误伤（#98 既有合法面不回退）。
	if err := validateGRPCEndpoint("otel-collector:4317"); err != nil {
		t.Errorf("plain host:port rejected: %v", err)
	}
}

// TestInit_GRPCPollutedEndpointRejectedWithoutEcho 钉住 #133 的 Init 级回归
// （E2E 面守卫，对照 HTTP 侧 #123 同款）：gRPC 缺省协议下携带 query token 的
// 端点必须显式 Init 失败且不回显 token——此前静默通过，token 经 gRPC 传输
// 静默丢弃（连接照建、鉴权头恒空）。校验发生在导出器构造之前，无网络动作。
func TestInit_GRPCPollutedEndpointRejectedWithoutEcho(t *testing.T) {
	_, err := Init(Config{
		ServiceName: "svc",
		Endpoint:    "127.0.0.1:4317?token=SECRET-TOKEN",
	})
	if err == nil {
		t.Fatal("Init with gRPC endpoint carrying query token must return an error (#133)")
	}
	if strings.Contains(err.Error(), "SECRET-TOKEN") {
		t.Errorf("Init error leaks endpoint token: %v", err)
	}
	if !strings.Contains(err.Error(), "Config.Headers") {
		t.Errorf("error should point at Config.Headers, got: %v", err)
	}
	// 空白端点同样在 Init 面拒绝（零拨号形态，#98 修复的「Init 成功却一次
	// 都不拨号」换入口复发）。
	if _, werr := Init(Config{ServiceName: "svc", Endpoint: "  127.0.0.1:4317  "}); werr == nil {
		t.Fatal("Init with whitespace-padded gRPC endpoint must return an error (#133)")
	}
	// fragment 端点同样在 Init 面拒绝（#325：与 HTTP 侧 #99 同口径，且不回显
	// fragment 内容）。
	_, err = Init(Config{ServiceName: "svc", Endpoint: "collector:4317#SECRET-TOKEN", Insecure: true})
	if err == nil {
		t.Fatal("Init with gRPC endpoint carrying fragment must return an error (#325)")
	}
	if strings.Contains(err.Error(), "SECRET-TOKEN") {
		t.Errorf("Init error leaks endpoint fragment: %v", err)
	}
	if !strings.Contains(err.Error(), "Config.Headers") {
		t.Errorf("fragment error should point at Config.Headers, got: %v", err)
	}
}
