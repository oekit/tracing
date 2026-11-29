module github.com/oekit/tracing/redisotel

go 1.26.0

// 嵌套模块：go-redis OpenTelemetry 追踪装饰器。
//
// 为什么要独立成模块（2026-11-28 治理审计）：go-redis + redisotel extra
// 此前平铺在 tracing 根 go.mod——只要 trace_id 真相源的消费方也被连带
// 拖进数据层模块图，违反 #37「重依赖关进子模块」纪律。全矩阵无任何仓
// import 本包（redisx 文档指引外部用户显式挂载），拆分零迁移成本。
require (
	github.com/redis/go-redis/extra/redisotel/v9 v9.24.0
	github.com/redis/go-redis/v9 v9.24.0
)

require (
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/go-logr/logr v1.4.4 // indirect
	github.com/go-logr/stdr v1.2.2 // indirect
	github.com/redis/go-redis/extra/rediscmd/v9 v9.24.0 // indirect
	go.opentelemetry.io/auto/sdk v1.2.1 // indirect
	go.opentelemetry.io/otel v1.47.0 // indirect
	go.opentelemetry.io/otel/log v1.47.0 // indirect
	go.opentelemetry.io/otel/metric v1.47.0 // indirect
	go.opentelemetry.io/otel/trace v1.47.0 // indirect
	go.uber.org/atomic v1.12.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
)
