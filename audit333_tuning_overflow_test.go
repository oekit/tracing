package tracing

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestValidateTuning_SecondsOverflowRejected 钉住 tracing#333：秒级 Tuning
// 字段超过 time.Duration 可表示上界（9223372036 秒）时显式报错，不静默回绕
// 成负 duration 后落进 SDK 的「缺省兜底」分支。
func TestValidateTuning_SecondsOverflowRejected(t *testing.T) {
	overflow := int(maxTuningSeconds) + 1
	if int64(overflow) <= maxTuningSeconds {
		t.Fatalf("test setup: overflow value %d not above max %d", overflow, maxTuningSeconds)
	}
	cases := []struct {
		name  string
		tune  Tuning
		field string
	}{
		{"flush interval overflow", Tuning{BatchFlushIntervalSec: overflow}, "BatchFlushIntervalSec"},
		{"batch export timeout overflow", Tuning{BatchExportTimeoutSec: overflow}, "BatchExportTimeoutSec"},
		{"export timeout overflow", Tuning{ExportTimeoutSec: overflow}, "ExportTimeoutSec"},
		{"metrics interval overflow", Tuning{MetricsIntervalSec: overflow}, "MetricsIntervalSec"},
		{"issue repro 9223372037 all seconds", Tuning{
			MetricsIntervalSec:    9223372037,
			BatchFlushIntervalSec: 9223372037,
			BatchExportTimeoutSec: 9223372037,
			ExportTimeoutSec:      9223372037,
		}, "BatchFlushIntervalSec"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateTuning(tc.tune)
			if err == nil {
				t.Fatalf("validateTuning(%+v) = nil, want overflow error", tc.tune)
			}
			if !strings.Contains(err.Error(), tc.field) {
				t.Errorf("error should name offending field %q, got: %v", tc.field, err)
			}
			if !strings.Contains(err.Error(), strconv.FormatInt(maxTuningSeconds, 10)) {
				t.Errorf("error should state upper bound %d, got: %v", maxTuningSeconds, err)
			}
		})
	}
}

// TestValidateTuning_BoundaryAndCapacity 边界：最大可表示秒值合法且换算为正
// duration；容量字段（BatchQueueSize）不受秒级上界约束。
func TestValidateTuning_BoundaryAndCapacity(t *testing.T) {
	maxSec := int(maxTuningSeconds)
	maxTune := Tuning{
		BatchFlushIntervalSec: maxSec,
		BatchExportTimeoutSec: maxSec,
		ExportTimeoutSec:      maxSec,
		MetricsIntervalSec:    maxSec,
	}
	if err := validateTuning(maxTune); err != nil {
		t.Fatalf("max representable seconds must be valid, got: %v", err)
	}
	if d := exportTimeout(maxTune); d <= 0 {
		t.Errorf("exportTimeout(max) = %v, want positive duration", d)
	}
	if d := metricsInterval(maxTune); d <= 0 {
		t.Errorf("metricsInterval(max) = %v, want positive duration", d)
	}
	opts := batchSpanProcessorOptions(maxTune)
	if len(opts) != 2 {
		t.Errorf("batchSpanProcessorOptions(max) produced %d options, want 2", len(opts))
	}
	if err := validateTuning(Tuning{BatchQueueSize: 9223372037}); err != nil {
		t.Errorf("BatchQueueSize is not a seconds field and must not inherit the seconds bound: %v", err)
	}
	// 换算单源对边界值产生正 duration（不溢出回绕）。
	if got := time.Duration(maxTuningSeconds) * time.Second; got <= 0 {
		t.Errorf("boundary conversion overflowed: %v", got)
	}
}

// TestInit_SecondsOverflowTuning_FailFastBeforeSideEffects 钉住 Init 级校验：
// 溢出 Tuning 在任何全局副作用之前报错（issue 复现形态）。
func TestInit_SecondsOverflowTuning_FailFastBeforeSideEffects(t *testing.T) {
	before := installed.Load()
	_, err := Init(Config{
		ServiceName: "probe-svc",
		Protocol:    "grpc",
		Endpoint:    "collector:4317",
		Insecure:    true,
		Tuning: Tuning{
			MetricsIntervalSec:    9223372037,
			BatchFlushIntervalSec: 9223372037,
			BatchExportTimeoutSec: 9223372037,
			ExportTimeoutSec:      9223372037,
		},
	})
	if err == nil {
		t.Fatal("Init with overflow seconds Tuning must return an error (#333)")
	}
	if !strings.Contains(err.Error(), "溢出") {
		t.Errorf("error should mention overflow, got: %v", err)
	}
	if installed.Load() != before {
		t.Fatal("overflow Tuning must fail before any global side effect")
	}
}
