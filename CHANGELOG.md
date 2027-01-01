## [redisotel/v0.1.2] — 2027-01-01

- gormotel：矩阵依赖地板对齐（pkg v0.94.4）与上游依赖升级（modernc.org/libc v1.83.3、glebarez/go-sqlite v1.23.0、golang.org/x/text v0.45.0 等）；redisotel：上游依赖升级（go.opentelemetry.io/otel v1.47.0 → v1.48.0）；无 API 变更

## [gormotel/v0.1.2] — 2027-01-01

- gormotel：矩阵依赖地板对齐（pkg v0.94.4）与上游依赖升级（modernc.org/libc v1.83.3、glebarez/go-sqlite v1.23.0、golang.org/x/text v0.45.0 等）；redisotel：上游依赖升级（go.opentelemetry.io/otel v1.47.0 → v1.48.0）；无 API 变更

## [v0.11.3] — 2027-01-01

- 矩阵依赖地板对齐：logx v0.19.2 → v0.20.2、pkg v0.93.0 → v0.94.4；无 API 变更

## [v0.11.2] — 2026-12-27

- hookotel: ClassifyPath 缺省折叠 UUID 段，url.template 基数不再随对象数无界增长（#331）
- HTTP OTLP 端点拒绝含空白（含首尾），与 gRPC 纪律对齐（#332）
- validateTuning 秒级字段补 time.Duration 溢出上界校验并点名报错（#333）

关联问题单：tracing#331、tracing#332、tracing#333。

## [v0.11.1] — 2026-12-26

- 修复 gRPC Endpoint 校验未拦截 fragment；修复 Provider.Shutdown(nil) panic（#325 #326）

关联问题单：tracing#325、tracing#326。

## [v0.11.0] — 2026-12-23

- fix: Shutdown 仅缓存终态错误，ctx 取消/超时可重试；re-Init DisableMetrics/空 Endpoint 关闭旧 MeterProvider 并切 noop
fix(traceid): nil ctx 归一 Background；api-lifecycle 注释 since 对齐 v0.10.0

## [v0.10.0] — 2026-12-22

- fix: Config.Insecure 与 https:// endpoint 冲突构造期 fail-fast；OTLP/HTTP endpoint 单次 url.Parse 统一凭据/query/fragment/path 守卫（无 scheme 历史形态保留）

## [v0.9.0] — 2026-12-22

- BREAKING: 删除 Config.OpenTracing 过渡兼容开关与 go.opentelemetry.io/contrib/propagators/ot 依赖——默认传播器组合固定为 B3 + W3C Baggage + W3C TraceContext

## [v0.8.0] — 2026-12-20

- feat: httpotel 预置 Transport 补 MaxIdleConnsPerHost=100（此前 Go 缺省 2 ⇒ 单 host 高并发连接反复建断）+ WithMaxIdleConnsPerHost 旋钮与克隆入口；Config.Tuning 调优面（batch 队列/刷写间隔/导出超时/指标读取间隔，零值=SDK 缺省兜底、秒级 yaml 友好）；TLS 面 CAFile/CA + ClientCert/ClientKey（grpc credentials/http TLSClientConfig，MinVersion 1.2，明文通道配 TLS 构造期报错）（tracing#300）

关联问题单：tracing#300。

## [v0.7.0] — 2026-12-10

- **BREAKING**: 缺省传播器组合摘除 OpenTracing 互操作项——上游 go.opentelemetry.io/contrib/propagators/ot 已宣告弃用（v1.48.0 为终版）；缺省组合收敛为 B3 + W3C Baggage + W3C TraceContext，仍与 OpenTracing 格式上游对接的服务置 Config.OpenTracing=true 即恢复 v0.6.x 组合（#266）
- feat(tracing): 新增 Config.OpenTracing 开关——置 true 时把 OpenTracing 互操作项插回传播组合（位置与 v0.6.x 历史组合逐位一致），供过渡期使用；契约面按 api-lifecycle 台账处理（根包 since 由 v0.5.1 复算为 v0.7.1）

关联问题单：tracing#266。

## [v0.6.1] — 2026-12-10

- feat(api-lifecycle): 根模块与 gormotel/redisotel 嵌套模块接入 API 生命周期清单与门禁（--check-compat-doc）（#252）; docs: 出站透传示例改 httpx（#265）; build(deps): all-deps 组升级收编 + propagators/ot SA1019 留痕豁免（迁移单 #266）（#260）; ci(security): 启用 CodeQL 定时扫描（oekit/oekit#388，首轮 0 告警）

## [redisotel/v0.1.1] — 2026-12-10

- feat(api-lifecycle): 根模块与 gormotel/redisotel 嵌套模块接入 API 生命周期清单与门禁（--check-compat-doc）（#252）; docs: 出站透传示例改 httpx（#265）; build(deps): all-deps 组升级收编 + propagators/ot SA1019 留痕豁免（迁移单 #266）（#260）; ci(security): 启用 CodeQL 定时扫描（oekit/oekit#388，首轮 0 告警）

## [gormotel/v0.1.1] — 2026-12-10

- feat(api-lifecycle): 根模块与 gormotel/redisotel 嵌套模块接入 API 生命周期清单与门禁（--check-compat-doc）（#252）; docs: 出站透传示例改 httpx（#265）; build(deps): all-deps 组升级收编 + propagators/ot SA1019 留痕豁免（迁移单 #266）（#260）; ci(security): 启用 CodeQL 定时扫描（oekit/oekit#388，首轮 0 告警）

## [v0.6.0] — 2026-12-09

- 新增 hookotel 子包：HTTP 客户端观测记录器（指标 http.client.requests/duration/failures，五属性标签），统一下游接入口径（#253）

关联问题单：tracing#253。

## [v0.5.1] — 2026-12-02

- feat(traceid): trace 贯穿桥收口（middleware#366 span 优先桥）——`NewIDWithLength(n)` 长度可配生成（≤0 取 IDLength=12 缺省、>64 截 MaxIDLength=64；32 位 W3C 平台口径不用再动包级常量）+ `SpanTraceFromContext(ctx) (string, bool)` 提取器形态的 span trace 桥（OTel span 在场时 APM trace 优先，`HasTraceID()` 不满足时 ("", false) 不猜）。otel trace API 面归本包，hmw 经 WithTraceIDSource 注入即得 span 优先且保持 otel-free（R3 根依赖棘轮口径）。

关联问题单：middleware#366。

## [redisotel/v0.1.0] — 2026-11-29

- **首版**：自 github.com/oekit/tracing 拆分为独立嵌套模块（随 tracing v0.5.0 同 train；首版无旧 API，无迁移面；行为与拆分前一致）。

## [gormotel/v0.1.0] — 2026-11-29

- **首版**：自 github.com/oekit/tracing 拆分为独立嵌套模块（随 tracing v0.5.0 同 train；首版无旧 API，无迁移面；行为与拆分前一致）。

## [v0.5.0] — 2026-11-29

- refactor(tracing)!: gormotel/redisotel 拆为嵌套模块——gorm/sqlite/go-redis 重依赖出根模块（#215）。#37 重依赖嵌套纪律：两包此前平铺根 go.mod，只要 trace_id 真相源的消费方（middleware/httpx/network）也被连带拖进数据层模块图。根 go.mod/go.sum 的 gorm/sqlite/go-redis 清零（tidy 实测 0 行）；import 路径不变，消费方按需 go get github.com/oekit/tracing/gormotel 或 /redisotel（全矩阵零仓 import 两包，零迁移面）。BREAKING（模块图）：go get 根模块不再携带两包。同 train 首发嵌套 gormotel/v0.1.0、redisotel/v0.1.0。

关联问题单：tracing#215。

## [v0.4.9] — 2026-11-23

- build: 依赖地板对齐（矩阵地板波次）——新地板：github.com/oekit/logx v0.12.1 github.com/oekit/pkg v0.60.0 。零行为变化；已发布产物的 go.mod 地板此前滞后于矩阵登记版本，本版把新地板焊进已发布产物。

## [v0.4.8] — 2026-11-18

- build: 矩阵依赖地板对齐(pkg v0.53.0)

## [v0.4.7] — 2026-11-16

- refactor: fmt.Errorf → oekit/pkg/errors 三形态对位替换（#520 替换波）+ 依赖地板抬至 pkg v0.52.0。文案逐字节同形（测试断言零修改），多 %w/%w 居中/哨兵前置形态按仓规保留

## [v0.4.6] — 2026-11-15

- Init 校验 ServiceName 非空 fail-fast（#168）：空串不再以最后一个 detector 身份压过 OTEL_RESOURCE_ATTRIBUTES 与 resource.Default，校验先于任何全局副作用
- newResource 保留部分探测结果（#169）：resource.New 返回部分资源+error 时优先用已探测属性并打带 err 的 WARN，不再整份丢弃回退 Default
- re-Init 后旧 instrumentation 契约显式化（#170）：doc 补硬契约（既有 instrumentation 必须重建），Init 替换分支打 WARN 点名风险

关联问题单：tracing#168、tracing#169、tracing#170。

## [v0.4.5] — 2026-11-13

- Provider/端点契约：Shutdown 不再无条件关全局 MeterProvider（#121）、traceid 测试独立模块去 hertz 依赖（#122）、无 scheme 端点凭据守卫（#123）、gormotel 裸 Option 改名（#132）、gRPC Endpoint 校验三形态补全（#133）

关联问题单：tracing#121、tracing#122、tracing#123、tracing#132、tracing#133。

## [v0.4.4] — 2026-11-13

- fix: gRPC Endpoint 拒绝 query/内嵌凭据/空白三类污染形态（#133）——host:port 形态内污染此前全部静默放行：query token 被 gRPC 传输静默丢弃（连接照建、鉴权头恒空，#99 故障模式复现）、内嵌凭据零拨号且违反「URL 凭据进访问日志」纪律、空白端点拨号目标被污染导出永不拨通；修复后三类显式报错并指向 Config.Headers（gRPC 鉴权走 OTLP metadata，与 HTTP 侧 #99/#123 同口径），错误不回显端点原值

关联问题单：tracing#133。

## [v0.4.3] — 2026-11-13

- 1 单修复：gormotel 裸 Option→GormOption（#132，编译期守卫）；地板对齐 pkg v0.47.0/core v0.15.1。

## [v0.4.2] — 2026-11-12

- Go 1.26 现代化：gormotel 导出签名 interface{}→any、并发 Init 测试 fan-out→wg.Go。纯等价重构，行为零变更。

## [v0.4.1] — 2026-11-12

- fix(init): parseOTLPHTTPEndpoint 无 scheme 分支显式拒绝带路径段，不再静默断供（#112）——"collector:4318/api/otel"（漏写 scheme 但带基址路径）此前被整串当 host:port 收下、basePath 恒空，最终导出打 https://collector:4318/v1/traces 而 /api/otel 段无声丢失：Init 成功、导出 404 循环，与 validateGRPCEndpoint「不合规输入报错，不静默断供」的既定纪律相悖；修复为无 scheme 且含 "/"（含尾斜杠）直接报错并提示补 scheme（"https://host:4318/api/otel"），错误不回显端点原值（无 scheme 形态也可能内嵌凭据，与内嵌凭据拒绝同一口径），补 parse 回归测试（基址路径/无端口带路径/尾斜杠三形态）
- fix(gormotel): recordSpanError 哨兵判定改 errors.Is，包装后的 ErrRecordNotFound 不再被误标 span 失败（#111）——switch == 是相等比较，经 fmt.Errorf("%w") 包装的 gorm.ErrRecordNotFound（业务「未命中」是最高频的被包装哨兵）此前不匹配，span 被 RecordError + SetStatus(codes.Error)，APM 上未命中查询全量报红，与「业务语义性错误不算失败」的口径相反；修复为 errors.Is 链逐层拆 %w（gorm.ErrRecordNotFound/driver.ErrSkip/io.EOF/sql.ErrNoRows 四哨兵，包装层级任意深命中），补 wrapped 哨兵回归测试（多级包装 × 4 哨兵）+ 真错误正向对照 + First 未命中全链路契约钉
- refactor(init): gRPC 与 HTTP 两条导出分支的 MeterProvider 装配尾段收敛到 assembleMeterProvider（#110）——reader+mp+runtime.Start+失败回滚 12 行在 init.go/otlphttp.go 两处逐字复制（连 DisableMetrics 早退回滚与「runtime.Start 必须显式指定 provider」关键注释都是双份维护），抽为单点后两分支各剩一行调用；另抽 applyCommonGrpcOpts 泛型帮助函数收编 grpc 分支 trace/metric 两组逐字复制的连接选项构建（Go 1.26 泛型，Option 构造器由调用方注入），行为无变化
- build: 依赖地板抬到 logx v0.10.0（地板跑步机：旧地板会焊进已发布产物且 tag 不可重推）

关联问题单：tracing#110、tracing#111、tracing#112。

## [v0.4.0] — 2026-11-11

- fix(init): gRPC 分支校验 Endpoint 形态，URL 形态端点不再静默断供（#98）——cfg.Endpoint 此前原样交给 otlptracegrpc/otlpmetricgrpc：URL 形态（http://host:port、https://host:port、带路径）Init 成功返回 provider，但 grpc 拨号目标解析不出可用地址、一次都不连，span/metric 在后台导出重试里无声耗尽（「服务正常但 APM 全黑」）；修复为镜像 http 分支的校验哲学——Endpoint 含 "://" 或 "/" 直接报错，错误点名 host:port 期望形态并指向 URL 端点改设 Protocol:"http"，不回显端点原值（URL 可能内嵌凭据）

关联问题单：oekit/tracing#98。

- fix(init): parseOTLPHTTPEndpoint 显式拒绝 URL 的 query/fragment，不再静默丢弃（#99）——query token 型鉴权（?api_key= / ?token=）此前解析后凭空消失：Init 成功、导出请求到达后端却不带 token，后端 401/403、OTLP 重试耗尽数据全丢，而配置里的 token「明明配了」；修复为与内嵌凭据同一纪律——报错并指向 Config.Headers（query 里的密钥同样会进访问日志/代理日志），fragment 本就不会发给服务端、出现即配置错误，错误不回显端点内容

关联问题单：oekit/tracing#99。

- fix(init): 并发 Init 加进程级互斥，全局 TracerProvider 不再可能指向已 Shutdown 僵尸（#100）——「Set* 装全局→Swap/关前任」是两步非原子序列且全程无锁，两个 goroutine 并发 Init 时 Set 顺序与 Swap 顺序相反（A.Set → B.Set → B.Swap → A.Swap）会让 A 的 Swap 拿到 pB 并将其 Shutdown，而全局位最后由 B.Set 写为 pB：之后所有业务 span 不再记录（IsRecording=false）且零报错；修复为包级 mutex 把「创建→Set*→Swap/关前任」整个临界区圈住，补并发 Init 回归测试（N 协程并发 Init 后断言全局 tracer 新 span 仍 IsRecording）

关联问题单：oekit/tracing#100。

- fix(gormotel): Row()/Rows() 的 span 口径补齐 + 生命周期边界文档化（#101）——Row()/Rows() 的 span 在游标建立后即结束，Scan/迭代期错误与耗时全部丢失（Scan 的 sql.ErrNoRows 不进 span，错误被归因为「DB 没问题」）；本轮两半处置：①可捕获半边已修——Row 路径的**查询期**错误（语法错/连接断）此前落在返回的 *sql.Row 里（gorm 的 db.Error 看不见、span 恒 Unset），现经 Statement.ConnPool 包装层用 Row.Err()（database/sql 为包装方提供的只读访问器，不消费游标）记进 span，与 Query/Exec 路径口径合一（recordSpanError 统一判定，业务语义错误仍保持 Unset），实证「查询在游标建立时已真实执行」；②Scan/迭代/Close 期在 gorm 回调模型内不可观察（Row()/Rows() 对 Statement.Dest 做 *sql.Row / *sql.Rows 具体类型断言，插件无法包装返回值），包文档「span 生命周期边界」一节点明并给出覆盖取数期的替代路径（Scan()/Find()/First() 全程覆盖），契约测试钉住文档不再失实 + 行为测试钉住边界

关联问题单：oekit/tracing#101。

- **feat(traceid)**: 「生成/桥接」能力落地为真实 API，文档三处宣称由「对齐实现」升级为「坐实能力」（#102）——`NewID()`（crypto/rand 驱动的 IDLength 位十六进制随机串，与既有 X-Trace-Id 的「UUID 前缀」形态一致；生成点唯一，hmw 标准栈与无框架入口都经此取新 ID，不留第二生成点）与 `FromSpanContext(sc)`（OTel SpanContext → trace_id 桥接：经 ContextWith 注入后日志 trace_id 与 APM trace 同源，双 ID 断轨闭合）；反方向（X-Trace-Id → SpanContext）不提供：12 位短 ID 不足 16 字节反推不出合法 OTel TraceID，跨进程恢复走 traceparent 由 OTel 传播器承担。新增公开 API ⇒ minor 升 v0.4.0

关联问题单：oekit/tracing#102。

现代语言特性贴合处：`for range int`（Go 1.22+，新增行为测试的确定性循环）。

## [v0.3.10] — 2026-11-10

- - build: 依赖地板对齐（floor sync，无代码变更）

## [v0.3.9] — 2026-11-09

- docs(httpotel): Transport 契约改述——追踪唯一入口 WrapTransport（#79）

关联问题单：tracing#79。

## [v0.3.8] — 2026-11-09

- fix(gormotel): db.system 映射补 postgres/sqlserver/mariadb/oracle/clickhouse，未知方言落 other_sql（#78）

关联问题单：tracing#78。

## [v0.3.7] — 2026-11-08

- fix(init): re-Init「metrics on→off→on」不再永久孤儿化第一个 on 的 MeterProvider（#68）——installed 只沿单链追踪最近一任 impl，off 的 Init 产出不了 meterProvider（#52 语义下旧 meter 面继续持有全局位导出），第二个 on 替换全局后第一个 on 的 meterProvider 彻底无人引用：周期读取器（15s）与 runtime collector 每 15s 向旧 endpoint 导出直到进程结束（ghost 指标流 + 泄漏 goroutine）；修复为 meter 面单独追踪「最近产出 meterProvider 的 Init」链（lastMeterProvider），本次装了 meterProvider 时关掉上一个持 meterProvider 的 impl 的 meter 面（shutdownOnce 幂等）；#52「未替换 meter 面时谁都不许关」语义不变

关联问题单：tracing#68。

## [v0.3.6] — 2026-11-08

- build: 依赖地板对齐——本版把 oekit 依赖地板抬到各依赖当前最新已发布版本（matrix-tools/scripts/align_floors.py 维护轮）

## [v0.3.5] — 2026-11-07

- docs(init): re-Init 对称关闭语义文档化 + #58 场景回归钉——空 Endpoint 时全局 Meter 不再指向已 Shutdown 实例（该缺陷已随 v0.3.4 修复，本轮钉住契约）（#58）
- fix(init): validateSampleRate——负值/NaN 报错、0 值 WARN「=全量采样」——配置写错不再静默变成 100% 成本暴涨（#59）
- docs: obs.WithTracing 空 Endpoint 什么都不装的缺口在 bootstrap/obs 侧修复（PR #106：本地 provider+传播器照装、WARN 点明未启用导出），本仓文档交叉声明（#60）

关联问题单：tracing#58、tracing#59、tracing#60。

## [v0.3.4] — 2026-11-06

- **BREAKING** fix(init): 重 Init 的旧 provider 关闭与全局替换对称化（[#50](https://github.com/oekit/tracing/issues/50)、[#52](https://github.com/oekit/tracing/issues/52)）——此前 `prev.Shutdown` 无条件执行，而 `otel.SetMeterProvider` 仅在本次产出 meterProvider 时才调用：重 Init 传 `DisableMetrics=true` 或 Endpoint="" 时全局 MeterProvider 仍指向旧实例却被关闭——打点零报错、导出静默全灭（与 v0.3.2 承诺「DisableMetrics=true ⇒ 全局 MeterProvider 保持原样」在重开场景相反）。修法：关闭对称化——本次也装了 meterProvider（全局已替换）才整体 Shutdown 旧 provider；否则只关 tracerProvider，旧 meterProvider 继续导出
- docs(traceid): README/doc.go 指向真实中间件位置（[#51](https://github.com/oekit/tracing/issues/51)）——两处宣称的 `traceid.Middleware()` 在本包不存在（按快速上手写 `h.Use(traceid.Middleware()...)` 直接编译失败）：正身在 oekit/middleware 的 hmw 标准栈（ekit 拆分时中间件留在 middleware 仓）。本包导出面 Key/HeaderKey/IDLength/ContextWith/FromContext 不变

关联问题单：tracing#50、tracing#51、tracing#52。

## [v0.3.3] — 2026-11-06

- build: 矩阵依赖地板对齐（维护轮 #233）

## [v0.3.2] — 2026-10-29

- feat: Config 新增 DisableMetrics（**不导出 OTLP Metrics**，含 Go runtime 指标）——collector 侧**没有 metrics 管线**时的止噪开关

OTel collector 只为**配了管线的 signal** 注册 gRPC service；collector 只有 traces 管线时，它对 MetricsService 回 `Unimplemented: unknown service opentelemetry.proto.collector.metrics.v1.MetricsService`，而本包的周期读取器**每 15s 推一次** ⇒ 表现为「服务一切正常，但日志每 15s 一条导出失败」。

此时这些指标**本来就无处可去**（collector 会丢弃）⇒ 置 `DisableMetrics: true` 即止噪：不建 OTLP metrics 导出器、不启动 Go runtime 指标采集、全局 MeterProvider 保持调用方原样（业务侧 `otel.Meter` 打点照常可用，只是不导出）。待 collector 配好 metrics 管线后把该字段改回 `false` 即恢复。

**零值 false = 保持既有行为**（新增字段不改任何既有调用方的行为面，无 opt-in 陷阱）；grpc 与 http 两条分支同一语义。

## [v0.3.1] — 2026-10-28

- chore(deps): 测试依赖的 sqlite 驱动换成纯 Go 实现，清掉 CGO 直接依赖（#37）

主模块 go.mod 把 `gorm.io/driver/sqlite` v1.6.0（CGO 驱动，包装 `mattn/go-sqlite3`）列为**直接依赖**，而本仓**生产代码一行都没用它**——它只出现在 `gormotel/gorm_test.go` 里（真实 sqlite 集成测试）⇒ CGO 依赖链随本仓流向所有消费方的模块图与 go.sum；且本仓测试在 `CGO_ENABLED=0` 下不可用。

换成**纯 Go 驱动** `github.com/glebarez/sqlite`（modernc 系）⇒ ① 本仓测试可在 `CGO_ENABLED=0` 下运行；② 主模块不再直接依赖任何 CGO 驱动。

配套：`modernc.org/sqlite` → v1.61.0（当前最新）、`github.com/glebarez/go-sqlite` → v1.23.0（均为 go 1.26 内可用的最高版），`go` 指令保持 1.26.0 不变（#37）

## [v0.3.0] — 2026-10-20

- Config 新增 Protocol（grpc 缺省 / http）与 Headers（两种协议都生效）——OTLP/HTTP 成为包内一条分支：装配 otlptracehttp/otlpmetrichttp，与 gRPC 分支同样的全局语义（TracerProvider + MeterProvider 含 runtime 指标 + 传播器 + 关闭被替换的旧 provider），换协议退回换一条传输；端点接受完整 signal URL / 基址 / 无 scheme 的 host:port 三种写法；未知 Protocol 报错不静默回落；端点不嵌凭据（凭据走 Headers，不进日志与错误信息）(#23)

## [v0.2.3] — 2026-10-19

- build: 矩阵内依赖地板对齐（align_floors 不动点）：logx v0.6.0 → v0.7.0

## [v0.2.2] — 2026-10-17

- fix(deps): logx 地板 v0.5.0 → v0.6.0（零代码改动）

# Changelog — oekit/tracing

由 ekit v0.34.0（git.enjoye.top/enjoydream/ekit，冻结维护）拆分而来。所有 notable 变更记录如下。

## [v0.2.1] — 2026-10-17

- fix(deps): 内部依赖地板 logx v0.1.9 → v0.5.0（LevelEnabler 线）；go 维持 1.26.0——OTel v1.4x 全家（otel/contrib/go-redis extra/grpc）最新版均声明 go≥1.25，暂不做生态级回退

## [v0.2.0] — 2026-10-15

可观测性统一轮：装饰器显式接入口径。

### Added
- `gormotel` 包：GORM OTel 追踪插件（原 ekit-gorm `gormx.NewOtelPlugin` 迁入更名 `NewPlugin`；
  `OtelOption` → `Option`；新增 `WithServerAddress(addr)` 显式配置 server.address）

### Breaking
- 删除逐字节重复包 `instrumentation/redis`（≡ `redisotel`）与 `instrumentation/httpotel`（≡ `httpotel`）
- `httpotel` 包名 `httpxotel` → `httpotel`（目录名=包名对齐）
- `gormotel` 删除 `WithoutServerAddress` 选项（server.address 改为 `WithServerAddress` 显式配置）

### 迁移
- `instrumentation/redis` → `redisotel`；`instrumentation/httpotel` → `httpotel`
- gormx 用户：`gormx.WithoutTracing()` 调用直接删除（核心默认已不注入）；
  需要 span 改 `db.Use(gormotel.NewPlugin())`

## [v0.1.0] — 2026-10-15

自 ekit v0.34.0（git.enjoye.top/enjoydream/ekit，冻结维护）拆分而来的初始公开版本，完成拆分稳定化：模块路径统一为 `github.com/oekit/tracing`，多轮拆分/合并收敛至当前模块边界，组织基建（共享 CI workflow、golangci v2、Dependabot）就位。