package tracing

import (
	"math"
	"time"

	pkgerrors "github.com/oekit/pkg/errors"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// Tuning 汇集 OTel SDK 批处理/导出/指标读取的调优参数（Config.Tuning）。
//
// 形态与矩阵内 redisx 的缺省值填充惯例同律：**零值 = 缺省兜底**——零值字段
// 不向 SDK 传对应 option，行为与「未调优」完全一致（v0.7.x 既有调用方零漂移）；
// 显式正值落位。秒级字段以 `Sec` 后缀表达（yaml 友好：`metricsIntervalSec: 30`）。
//
// 生效范围：仅 Endpoint 非空（存在 OTLP 导出器/周期读取器）时适用；Endpoint
// 为空的本地 provider 无导出管线，Tuning 不适用即忽略（不会报错）。
type Tuning struct {
	// BatchQueueSize 是 span 批处理器的排队容量（SDK BatchSpanProcessor 的
	// MaxQueueSize）。零值 = SDK 缺省 2048；队列写满时 span 被丢弃（不阻塞
	// 业务路径）——高吞吐服务报「队列满丢 span」时调大。
	BatchQueueSize int

	// BatchFlushIntervalSec 是批构造周期（SDK BatchSpanProcessor 的
	// BatchTimeout，两次导出之间的最大等待）。零值 = SDK 缺省 5s；调小降
	// 导出时延、增导出请求数，调大反之。
	BatchFlushIntervalSec int

	// BatchExportTimeoutSec 是单批导出的取消超时（SDK BatchSpanProcessor
	// 的 ExportTimeout）。零值 = SDK 缺省 30s；超时后该批被取消，不阻塞
	// 后续批次。
	BatchExportTimeoutSec int

	// ExportTimeoutSec 是 OTLP 导出器单次导出请求的超时（otlp grpc/http
	// 导出器的 WithTimeout），trace 与 metrics 两个 signal 同时生效。
	// 零值 = SDK 缺省 10s。
	ExportTimeoutSec int

	// MetricsIntervalSec 是指标周期读取器的读取间隔。零值 = 本仓历史缺省
	// 15s（与旧 obs-opentelemetry/provider 一致；**非** SDK 缺省 60s——
	// 零值语义保持既有行为，不随 SDK 缺省漂移）。
	MetricsIntervalSec int
}

// validateTuning 校验 Tuning 负值面（#300）：秒级/容量字段的负值是配置错误
// （YAML 类型写错/单位误解的高频产物），与 SampleRate 负值同一纪律——构造期
// 报错点名（缺省兜底与显式落位之外的第三种取值必须显式报错，不静默取绝对值
// 或回落缺省）。零值 = 缺省兜底，合法。
//
// 上界校验（tracing#333）：秒级字段换算 time.Duration(v) * time.Second 在
// > math.MaxInt64/int64(time.Second)（9223372036 秒）时回绕为负 duration，
// 静默落进 SDK 的 <= 0「缺省兜底」分支——这是零值/正值之外的第三种取值，
// 按本文件自订纪律显式报错，不静默回落缺省。
func validateTuning(t Tuning) error {
	for _, c := range []struct {
		name    string
		value   int
		seconds bool // 秒级字段：额外校验 time.Duration 可表示上界
	}{
		{"BatchQueueSize", t.BatchQueueSize, false},
		{"BatchFlushIntervalSec", t.BatchFlushIntervalSec, true},
		{"BatchExportTimeoutSec", t.BatchExportTimeoutSec, true},
		{"ExportTimeoutSec", t.ExportTimeoutSec, true},
		{"MetricsIntervalSec", t.MetricsIntervalSec, true},
	} {
		if c.value < 0 {
			return pkgerrors.Newf("tracing: Tuning.%s = %d: 负值是配置错误（零值=SDK 缺省兜底，正值=显式落位），不静默取缺省", c.name, c.value)
		}
		if c.seconds && int64(c.value) > maxTuningSeconds {
			return pkgerrors.Newf("tracing: Tuning.%s = %d: 秒值溢出 time.Duration（上限 %d 秒，约 292 年），不可表示，显式报错不静默回落缺省", c.name, c.value, maxTuningSeconds)
		}
	}
	return nil
}

// maxTuningSeconds 是秒级 Tuning 字段不溢出 time.Duration 的最大取值
// （math.MaxInt64 / time.Second，9223372036 秒）。
const maxTuningSeconds = math.MaxInt64 / int64(time.Second)

// exportTimeout 返回 OTLP 导出器单次导出请求的超时（Config.Tuning.ExportTimeoutSec
// 的秒→duration 换算单源）。零值返回 0 = 不设，SDK 走自身缺省（grpc/http 均 10s）。
func exportTimeout(t Tuning) time.Duration {
	if t.ExportTimeoutSec <= 0 {
		return 0
	}
	return time.Duration(t.ExportTimeoutSec) * time.Second
}

// metricsInterval 返回指标周期读取器的读取间隔（单源）。零值 = 本仓历史缺省
// metricExportInterval（15s）；负值已在 validateTuning 拒绝，不会走到这里。
func metricsInterval(t Tuning) time.Duration {
	if t.MetricsIntervalSec <= 0 {
		return metricExportInterval
	}
	return time.Duration(t.MetricsIntervalSec) * time.Second
}

// batchSpanProcessorOptions 装配 trace 批处理器的调优 options（grpc/http 两
// 导出分支共用单源，#182 同律）：零值字段不传对应 option ⇒ SDK 缺省兜底。
// 修复前两分支各写一处裸 NewBatchSpanProcessor(exp)，调优参数无处安放。
func batchSpanProcessorOptions(t Tuning) []sdktrace.BatchSpanProcessorOption {
	var opts []sdktrace.BatchSpanProcessorOption
	if t.BatchQueueSize > 0 {
		opts = append(opts, sdktrace.WithMaxQueueSize(t.BatchQueueSize))
	}
	if t.BatchFlushIntervalSec > 0 {
		opts = append(opts, sdktrace.WithBatchTimeout(time.Duration(t.BatchFlushIntervalSec)*time.Second))
	}
	if t.BatchExportTimeoutSec > 0 {
		opts = append(opts, sdktrace.WithExportTimeout(time.Duration(t.BatchExportTimeoutSec)*time.Second))
	}
	return opts
}
