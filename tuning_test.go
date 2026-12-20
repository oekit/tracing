package tracing

import (
	"context"
	"strings"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// TestValidateTuning_NegativeRejected 钉住 #300：Tuning 负值是配置错误（YAML
// 类型写错/单位误解的高频产物），构造期报错点名字段，不静默取缺省。
func TestValidateTuning_NegativeRejected(t *testing.T) {
	cases := []struct {
		name  string
		tune  Tuning
		field string
	}{
		{"negative queue size", Tuning{BatchQueueSize: -1}, "BatchQueueSize"},
		{"negative flush interval", Tuning{BatchFlushIntervalSec: -5}, "BatchFlushIntervalSec"},
		{"negative batch export timeout", Tuning{BatchExportTimeoutSec: -1}, "BatchExportTimeoutSec"},
		{"negative export timeout", Tuning{ExportTimeoutSec: -3}, "ExportTimeoutSec"},
		{"negative metrics interval", Tuning{MetricsIntervalSec: -1}, "MetricsIntervalSec"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateTuning(tc.tune)
			if err == nil {
				t.Fatalf("validateTuning(%+v) = nil, want error", tc.tune)
			}
			if !strings.Contains(err.Error(), tc.field) {
				t.Errorf("error should name the offending field %q, got: %v", tc.field, err)
			}
		})
	}
	// 零值 = 缺省兜底，合法
	if err := validateTuning(Tuning{}); err != nil {
		t.Errorf("zero Tuning must be valid, got: %v", err)
	}
}

// TestInit_NegativeTuning_FailFastBeforeSideEffects 钉住 Init 级校验：负值
// Tuning 在任何全局副作用之前报错。
func TestInit_NegativeTuning_FailFastBeforeSideEffects(t *testing.T) {
	before := installed.Load()
	_, err := Init(Config{
		ServiceName: "svc",
		Endpoint:    "localhost:4317",
		Tuning:      Tuning{BatchQueueSize: -1},
	})
	if err == nil {
		t.Fatal("Init with negative Tuning.BatchQueueSize must return an error (#300)")
	}
	if !strings.Contains(err.Error(), "BatchQueueSize") {
		t.Errorf("error should name the offending field, got: %v", err)
	}
	if installed.Load() != before {
		t.Fatal("negative Tuning must fail before any global side effect (no provider installed)")
	}
}

// TestBatchSpanProcessorOptions_ZeroMeansSDKDefault 钉住零值语义：全零 Tuning
// 不产生任何 BSP option（SDK 缺省兜底，与「未调优」完全一致）。
func TestBatchSpanProcessorOptions_ZeroMeansSDKDefault(t *testing.T) {
	if got := batchSpanProcessorOptions(Tuning{}); len(got) != 0 {
		t.Errorf("zero Tuning produced %d BSP options, want 0 (SDK defaults must stay untouched)", len(got))
	}
}

// TestBatchSpanProcessorOptions_ExplicitLands 钉住显式落位：各字段换算成
// duration 后逐项生效。
func TestBatchSpanProcessorOptions_ExplicitLands(t *testing.T) {
	opts := batchSpanProcessorOptions(Tuning{
		BatchQueueSize:        4096,
		BatchFlushIntervalSec: 2,
		BatchExportTimeoutSec: 10,
	})
	if len(opts) != 3 {
		t.Fatalf("got %d BSP options, want 3", len(opts))
	}
	var bsp sdktrace.BatchSpanProcessorOptions
	for _, o := range opts {
		o(&bsp)
	}
	if bsp.MaxQueueSize != 4096 {
		t.Errorf("MaxQueueSize = %d, want 4096", bsp.MaxQueueSize)
	}
	if bsp.BatchTimeout != 2*time.Second {
		t.Errorf("BatchTimeout = %v, want 2s", bsp.BatchTimeout)
	}
	if bsp.ExportTimeout != 10*time.Second {
		t.Errorf("ExportTimeout = %v, want 10s", bsp.ExportTimeout)
	}
}

// TestExportTimeout 钉住导出器请求超时的零值/显值换算单源。
func TestExportTimeout(t *testing.T) {
	if got := exportTimeout(Tuning{}); got != 0 {
		t.Errorf("exportTimeout(zero) = %v, want 0 (= leave exporter at its SDK default)", got)
	}
	if got := exportTimeout(Tuning{ExportTimeoutSec: 45}); got != 45*time.Second {
		t.Errorf("exportTimeout(45) = %v, want 45s", got)
	}
}

// TestMetricsInterval 钉住指标读取间隔：零值 = 本仓历史缺省 15s（**非** SDK
// 缺省 60s——零值语义保持既有行为，不随 SDK 缺省漂移）。
func TestMetricsInterval(t *testing.T) {
	if got := metricsInterval(Tuning{}); got != metricExportInterval {
		t.Errorf("metricsInterval(zero) = %v, want historical default %v (not the SDK default 60s)", got, metricExportInterval)
	}
	if got := metricsInterval(Tuning{MetricsIntervalSec: 30}); got != 30*time.Second {
		t.Errorf("metricsInterval(30) = %v, want 30s", got)
	}
}

// TestInit_TuningExplicit_Succeeds 钉住显式调优的 Init 级通路：grpc 分支
// 全字段显式落位 + 指标间隔调整，Init/Shutdown 正常往返。
func TestInit_TuningExplicit_Succeeds(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping exporter test in -short mode: shutdown flush may attempt network")
	}
	p, err := Init(Config{
		ServiceName: "svc-tuned",
		Endpoint:    "localhost:4317",
		Insecure:    true,
		Tuning: Tuning{
			BatchQueueSize:        4096,
			BatchFlushIntervalSec: 2,
			BatchExportTimeoutSec: 10,
			ExportTimeoutSec:      20,
			MetricsIntervalSec:    30,
		},
	})
	if err != nil {
		t.Fatalf("Init() with explicit Tuning error: %v", err)
	}
	if p == nil {
		t.Fatal("Init() returned nil provider")
	}
	_ = p.Shutdown(context.Background())
}

// TestInit_EmptyEndpoint_TuningIgnored 钉住文档口径：Endpoint 为空的本地
// provider 无导出管线，Tuning 不适用即忽略（不报错）。
func TestInit_EmptyEndpoint_TuningIgnored(t *testing.T) {
	p, err := Init(Config{
		ServiceName: "svc-local",
		Tuning:      Tuning{BatchQueueSize: 4096, MetricsIntervalSec: 30},
	})
	if err != nil {
		t.Fatalf("Init() with Tuning but empty Endpoint error: %v", err)
	}
	impl, ok := p.(*providerImpl)
	if !ok || impl.tracerProvider == nil || impl.meterProvider != nil {
		t.Fatalf("empty endpoint must keep local-provider semantics: %T", p)
	}
	_ = p.Shutdown(context.Background())
}
