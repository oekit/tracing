package tracing

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// TestShutdown_RetryAfterContextError 钉住状态机修复：旧实现用 sync.Once
// 永久缓存首次 Shutdown 结果——首次 ctx 取消/超时被缓存后，后续正常 ctx
// 的 Shutdown 直接返回旧错误、无法重试 flush。新语义：ctx 错误不置终态，
// 后续调用重试；OTel 已 shutdown 的结果（tracer nil、meter
// metric.ErrReaderShutdown）归并成功并收敛 done。
func TestShutdown_RetryAfterContextError(t *testing.T) {
	for _, retryErr := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(retryErr.Error(), func(t *testing.T) {
			tracerCalls := 0
			meterCalls := 0
			p := &providerImpl{
				shutdownTracer: func(context.Context) error {
					tracerCalls++
					if tracerCalls == 1 {
						return retryErr
					}
					return nil // OTel TracerProvider 已 shutdown 后返回 nil
				},
				shutdownMeter: func(context.Context) error {
					meterCalls++
					if meterCalls == 1 {
						return retryErr
					}
					return metric.ErrReaderShutdown // OTel MeterProvider already shutdown
				},
			}

			if err := p.Shutdown(context.Background()); !errors.Is(err, retryErr) {
				t.Fatalf("first Shutdown err = %v, want %v", err, retryErr)
			}
			if tracerCalls != 1 || meterCalls != 1 {
				t.Fatalf("first Shutdown calls: tracer=%d meter=%d, want 1/1", tracerCalls, meterCalls)
			}

			// ctx 取消/超时未缓存为终态：正常 ctx 必须重试并收敛成功
			if err := p.Shutdown(context.Background()); err != nil {
				t.Fatalf("retry Shutdown after ctx error should converge to success, got: %v", err)
			}
			if tracerCalls != 2 || meterCalls != 2 {
				t.Fatalf("retry Shutdown calls: tracer=%d meter=%d, want 2/2 (ctx error must not be cached)", tracerCalls, meterCalls)
			}

			// 收敛 done 后不再调用 provider，重复调用仍返回成功
			if err := p.Shutdown(context.Background()); err != nil {
				t.Fatalf("third Shutdown err = %v, want nil (done cached)", err)
			}
			if tracerCalls != 2 || meterCalls != 2 {
				t.Fatalf("done Shutdown calls: tracer=%d meter=%d, want 2/2", tracerCalls, meterCalls)
			}
		})
	}
}

// TestShutdown_TerminalErrorCached 钉住「确认终态才 done」的另一半：非 ctx
// 的关闭错误是终态，首次返回后缓存，后续重复调用返回同一错误且不再执行
// provider 关闭。
func TestShutdown_TerminalErrorCached(t *testing.T) {
	boom := errors.New("terminal shutdown failure")
	calls := 0
	p := &providerImpl{
		shutdownTracer: func(context.Context) error {
			calls++
			return boom
		},
	}
	for i := range 3 {
		if err := p.Shutdown(context.Background()); !errors.Is(err, boom) {
			t.Fatalf("Shutdown call %d err = %v, want %v", i+1, err, boom)
		}
	}
	if calls != 1 {
		t.Fatalf("terminal error should be cached, provider shutdown called %d times, want 1", calls)
	}
}

// TestShutdown_ConcurrentSingleExecution 钉住 shutdownMu 串行化：并发
// Shutdown 只执行一次关闭（后到者等待后看到 done 结果），全部返回成功。
func TestShutdown_ConcurrentSingleExecution(t *testing.T) {
	var calls atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	p := &providerImpl{
		shutdownTracer: func(context.Context) error {
			calls.Add(1)
			close(entered)
			<-release
			return nil
		},
	}

	const goroutines = 8
	errs := make([]error, goroutines)
	var wg sync.WaitGroup
	for i := range goroutines {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			errs[idx] = p.Shutdown(context.Background())
		}(i)
	}
	<-entered // 首个调用已进入关闭临界区
	close(release)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("goroutine %d Shutdown err = %v, want nil", i, err)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("concurrent Shutdown executed provider close %d times, want 1", got)
	}
}

// TestShutdown_RealProvider_RetryAfterCanceledCtx 用真实 OTel provider 复现
// 旧缺陷形态：首调用 ctx 已取消 → Shutdown 返回 context.Canceled（旧
// sync.Once 会永久缓存）；后续正常 ctx 调用必须重试并收敛成功（OTel
// tracer already-shutdown 返回 nil、meter reader already-shutdown 归并成功）。
func TestShutdown_RealProvider_RetryAfterCanceledCtx(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping exporter test in -short mode")
	}
	p, err := Init(Config{ServiceName: "svc-retry", Endpoint: "localhost:4317", Insecure: true})
	if err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.Shutdown(canceledCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("first Shutdown with canceled ctx err = %v, want context.Canceled", err)
	}
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatalf("retry Shutdown with normal ctx should converge success, got: %v", err)
	}
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatalf("third Shutdown err = %v, want nil", err)
	}
}

// TestInit_ReInitWithoutMetrics_StopsOldMeter 钉住 re-Init 关闭 metrics
// （DisableMetrics=true 或 Endpoint 空）时必须真正停止旧 MeterProvider：
// 关闭旧实例（周期读取器/runtime collector 停摆，不再幽灵导出）并把全局
// MeterProvider 换为 noop；旧实例后续 Shutdown 收敛成功。
//
// 用 lastMeterProvider 注入缝 + ManualReader 构造旧 mp，避免真实网络。
func TestInit_ReInitWithoutMetrics_StopsOldMeter(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
	}{
		{
			name: "DisableMetrics",
			cfg: Config{
				ServiceName:    "svc-reinit-off",
				Endpoint:       "localhost:4317",
				Insecure:       true,
				DisableMetrics: true,
			},
		},
		{
			name: "EmptyEndpoint",
			cfg:  Config{ServiceName: "svc-reinit-off"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			oldInstalled := installed.Swap(nil)
			oldLast := lastMeterProvider.Swap(nil)
			oldGlobal := otel.GetMeterProvider()
			t.Cleanup(func() {
				lastMeterProvider.Store(oldLast)
				installed.Store(oldInstalled)
				if otel.GetMeterProvider() != oldGlobal {
					otel.SetMeterProvider(oldGlobal)
				}
			})

			reader := metric.NewManualReader()
			oldMP := metric.NewMeterProvider(metric.WithReader(reader))
			oldImpl := &providerImpl{meterProvider: oldMP}
			lastMeterProvider.Store(oldImpl)

			p, err := Init(tc.cfg)
			if err != nil {
				t.Fatalf("Init() error: %v", err)
			}
			defer func() { _ = p.Shutdown(context.Background()) }()

			gotMP := otel.GetMeterProvider()
			if gotMP == oldMP {
				t.Fatal("re-Init without metrics left the old MeterProvider as global (ghost export)")
			}
			if _, ok := gotMP.(noop.MeterProvider); !ok {
				t.Fatalf("global MeterProvider = %T, want noop.MeterProvider", gotMP)
			}
			if lastMeterProvider.Load() != nil {
				t.Fatal("lastMeterProvider must be cleared after stopping old meter")
			}

			// 旧 MeterProvider 已被真正关闭：ManualReader Collect 返回 ErrReaderShutdown
			var rm metricdata.ResourceMetrics
			if err := reader.Collect(context.Background(), &rm); !errors.Is(err, metric.ErrReaderShutdown) {
				t.Fatalf("old MeterProvider was not stopped: Collect err = %v, want ErrReaderShutdown", err)
			}
			// 原持有方 Shutdown 必须收敛成功（不把 already-shutdown 抛给调用方）
			if err := oldImpl.Shutdown(context.Background()); err != nil {
				t.Fatalf("old provider Shutdown after Init OFF should converge success, got: %v", err)
			}
		})
	}
}

// TestInit_FirstDisableMetrics_LeavesGlobalMeterUntouched 护栏：首次即
// DisableMetrics（此前没有本包安装的 MeterProvider）保持调用方原有全局
// MeterProvider 原样——不得误把调用方自定义/测试注入的 provider 覆盖成 noop。
func TestInit_FirstDisableMetrics_LeavesGlobalMeterUntouched(t *testing.T) {
	oldInstalled := installed.Swap(nil)
	oldLast := lastMeterProvider.Swap(nil)
	oldGlobal := otel.GetMeterProvider()
	sentinel := metric.NewMeterProvider()
	otel.SetMeterProvider(sentinel)
	t.Cleanup(func() {
		lastMeterProvider.Store(oldLast)
		installed.Store(oldInstalled)
		if otel.GetMeterProvider() != oldGlobal {
			otel.SetMeterProvider(oldGlobal)
		}
	})

	p, err := Init(Config{
		ServiceName:    "svc-first-off",
		Endpoint:       "localhost:4317",
		Insecure:       true,
		DisableMetrics: true,
	})
	if err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	defer func() { _ = p.Shutdown(context.Background()) }()

	if got := otel.GetMeterProvider(); got != sentinel {
		t.Fatalf("first DisableMetrics replaced caller's global MeterProvider: %T != %T", got, sentinel)
	}
}
