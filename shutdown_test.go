package tracing

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/sdk/metric"
)

// TestShutdown_DisplacedHolderConvergesAfterOff 钉住 re-Init OFF 的新语义：
// Init#1(metrics ON) → Init#2(DisableMetrics/空 Endpoint) 会立即关闭旧
// MeterProvider 并把全局位换成 noop——旧周期读取器/runtime collector 停止
// 导出（不再幽灵指标），全局也不指向已 Shutdown 僵尸（替代 #52/#121 旧
// 「旧 meter 继续持有全局位」语义）。原持有方后调用 Shutdown 时两面均已
// shutdown：OTel already-shutdown 结果收敛成功，不向调用方抛 ErrReaderShutdown。
func TestShutdown_DisplacedHolderConvergesAfterOff(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping exporter test in -short mode: shutdown flush may attempt network")
	}

	p1, err := Init(Config{ServiceName: "svc-a", Endpoint: "localhost:4317", Insecure: true})
	if err != nil {
		t.Fatalf("first Init() error: %v", err)
	}
	mp1 := otel.GetMeterProvider()
	impl1, ok := p1.(*providerImpl)
	if !ok || impl1.meterProvider == nil {
		t.Fatalf("first provider has no meter provider: %T", p1)
	}

	// Init#2：DisableMetrics ⇒ 关闭旧 mp 并把全局换 noop
	p2, err := Init(Config{ServiceName: "svc-b", Endpoint: "localhost:4317", Insecure: true, DisableMetrics: true})
	if err != nil {
		t.Fatalf("second Init() error: %v", err)
	}

	gotMP := otel.GetMeterProvider()
	if gotMP == mp1 {
		t.Fatal("re-Init DisableMetrics left the old MeterProvider as global (ghost export)")
	}
	if _, ok := gotMP.(noop.MeterProvider); !ok {
		t.Fatalf("global MeterProvider after re-Init OFF = %T, want noop.MeterProvider", gotMP)
	}

	// 原持有方退出（README 推荐写法）：两面已 shutdown，必须收敛成功。
	if err := p1.Shutdown(context.Background()); err != nil {
		t.Fatalf("displaced holder Shutdown should converge success, got: %v", err)
	}

	// 铁证：旧 MeterProvider 已被真正关闭（重复 Shutdown 收 ErrReaderShutdown）。
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := impl1.meterProvider.Shutdown(ctx); !errors.Is(err, metric.ErrReaderShutdown) {
		t.Fatalf("old MeterProvider was not stopped by re-Init OFF: err=%v, want ErrReaderShutdown", err)
	}
	if got := otel.GetMeterProvider(); got != gotMP {
		t.Fatalf("holder Shutdown replaced global MeterProvider: %T != %T", got, gotMP)
	}

	_ = p2.Shutdown(context.Background())
}

// TestShutdown_CurrentHolderFlushesMeter 钉住当前持有方照常 Shutdown——
// 进程退出前 flush 的契约不变（与旧 #121 另一半一致）：不得为护全局位
// 而跳过 flush。
func TestShutdown_CurrentHolderFlushesMeter(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping exporter test in -short mode: shutdown flush may attempt network")
	}

	p, err := Init(Config{ServiceName: "svc-current", Endpoint: "localhost:4317", Insecure: true})
	if err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	impl, ok := p.(*providerImpl)
	if !ok || impl.meterProvider == nil {
		t.Fatalf("provider has no meter provider: %T", p)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := p.Shutdown(ctx); err != nil && errors.Is(err, metric.ErrReaderShutdown) {
		t.Fatalf("current holder Shutdown should flush (not skip): %v", err)
	}
	// 铁证：meter 面确实被关闭（再次 Shutdown 收 ErrReaderShutdown），
	// 而非被跳过（活实例二次 Shutdown 才会走到 reader 已关的错误面）。
	if err := impl.meterProvider.Shutdown(ctx); !errors.Is(err, metric.ErrReaderShutdown) {
		t.Fatalf("meter face should have been really shut down by current holder, second Shutdown err = %v (want ErrReaderShutdown)", err)
	}
}

// TestShutdown_NilCtxFallback 钉住 #326：Shutdown(nil) 视同 Background，
// 导出 provider（BatchSpanProcessor 在场）不得 nil 解引用 panic，且能正常
// 关闭收敛（再次 Shutdown 幂等成功）。
func TestShutdown_NilCtxFallback(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping exporter test in -short mode: shutdown flush may attempt network")
	}

	p, err := Init(Config{ServiceName: "svc-nil-ctx", Endpoint: "localhost:4317", Insecure: true})
	if err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	var nilCtx context.Context
	// 目标地址不可达时 flush 会返回导出错误（非 ctx 终态）——这里的关键是
	// 不得 panic，且按 Background 语义走完关闭状态机（结果被缓存，重复调用
	// 返回同一终态）。
	err = p.Shutdown(nilCtx)
	if err2 := p.Shutdown(nilCtx); (err == nil) != (err2 == nil) || (err != nil && err.Error() != err2.Error()) {
		t.Fatalf("repeated Shutdown(nil) not idempotent: first=%v second=%v", err, err2)
	}
}

// TestShutdown_IdempotentCachedResult 钉住成功后的幂等护栏：首次 Shutdown
// 成功（本地 provider 零网络）即置 done，重复调用返回同一成功结果。
func TestShutdown_IdempotentCachedResult(t *testing.T) {
	p, err := Init(Config{ServiceName: "svc-once"})
	if err != nil {
		t.Fatalf("Init() error: %v", err)
	}
	for i := range 3 {
		if err := p.Shutdown(context.Background()); err != nil {
			t.Fatalf("Shutdown call %d err = %v, want nil", i+1, err)
		}
	}
}
