module github.com/oekit/tracing/gormotel

go 1.26.0

// 嵌套模块：GORM OpenTelemetry 追踪插件。
//
// 为什么要独立成模块（2026-11-28 治理审计）：gorm.io/gorm + sqlite 驱动
// 此前平铺在 tracing 根 go.mod——traceid/根包的消费方（middleware/httpx/
// network 只要 trace_id 真相源）也被连带拖进数据层模块图，违反 #37
// 「重依赖关进子模块」纪律。全矩阵无任何仓 import 本包（gormx 文档指引
// 外部用户显式挂载），拆分零迁移成本。
//
// 隔离方向是「父←子」：只 import tracing 根的消费者不拉进 gorm。
require (
	github.com/oekit/pkg v0.69.1
	go.opentelemetry.io/otel v1.47.0
	go.opentelemetry.io/otel/trace v1.47.0
	gorm.io/gorm v1.31.2
)

require (
	github.com/glebarez/sqlite v1.11.0
	go.opentelemetry.io/otel/sdk v1.47.0
)

require (
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/glebarez/go-sqlite v1.21.2 // indirect
	github.com/go-logr/logr v1.4.4 // indirect
	github.com/go-logr/stdr v1.2.2 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/jinzhu/inflection v1.0.0 // indirect
	github.com/jinzhu/now v1.1.5 // indirect
	github.com/mattn/go-isatty v0.0.17 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	go.opentelemetry.io/auto/sdk v1.2.1 // indirect
	go.opentelemetry.io/otel/log v1.47.0 // indirect
	go.opentelemetry.io/otel/metric v1.47.0 // indirect
	golang.org/x/sys v0.48.0 // indirect
	golang.org/x/text v0.20.0 // indirect
	modernc.org/libc v1.22.5 // indirect
	modernc.org/mathutil v1.5.0 // indirect
	modernc.org/memory v1.5.0 // indirect
	modernc.org/sqlite v1.23.1 // indirect
)
