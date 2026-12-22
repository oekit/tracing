# API 兼容口径

> **口径单源**：三档分级、breaking 定义、`since` 复算公式、嵌套模块边界与
> `symbols` `remove` 纪律统一见 [`oekit/matrix-tools/docs/api-lifecycle-guide.md`](https://github.com/oekit/matrix-tools/blob/main/docs/api-lifecycle-guide.md)。

本仓按 oekit 的 api-lifecycle 治理清单管理导出面稳定性：各模块的
`api-lifecycle.yaml` 是声明面，各包 package doc 的 `// 生命周期: <级别>` 标记是
可执行面，`matrix-tools/scripts/api_lifecycle_gate.py` 在 CI 双向核对「清单 ↔
包注释标记 ↔ 生产包集合」三处一致（新增包未登记 / level 与标记不一致 / 标记
缺失或重复 ⇒ 红），并开启 `--check-compat-doc` 核对本表与各模块台账的
level / since 逐条一致。

## 三档定义

- **Experimental**：可随时改、删、拆，不承诺任何兼容；升级风险自负。适用于
  消费方为零、接口仍在演进，或测试辅助/生成代码类的包。
- **Stable**：同一 minor 线内只允许 additive（新增导出符号、新增方法且给零值
  默认实现、新增错误值）；跨 minor 需要破坏性变更时，先走降级流程（降为
  Experimental + 公告）再改——降级是承诺的兑现方式，不是违约。
- **Deprecated**：本身仍按 Stable 兼容，但必须给替代符号与迁移路径；删除只
  发生在 minor 版本边界，且 CHANGELOG 必须带 BREAKING 段。

`breaking = 改已有导出符号的签名 / 改可观测语义 / 改默认值 / 删导出符号`。
修 bug（行为向文档已声明的语义收敛）不算 breaking。

## 本仓承诺

`since` 列即各包**当前级别的承诺起点**（口径书第二节公式）：

| 模块 | 包 | 级别 | since | 说明 |
|---|---|---|---|---|
| 根模块 | `.`（根包） | Stable | v0.10.0 | OTel 一键初始化（Init/Config、OTLP gRPC/HTTP 双协议、TracerProvider/MeterProvider/传播器、Shutdown）；v0.9.0 移除 OpenTracing 过渡开关（默认传播器固定 B3 + Baggage + TraceContext）；v0.10.0 HTTP 端点 https:// + Insecure=true 冲突 fail-fast、端点守卫统一单条 url.Parse 路径 |
| 根模块 | `httpotel` | Experimental | v0.2.1 | 标准库 net/http 的 OTel Transport 封装（Transport/WrapTransport），外部消费方为零 |
| 根模块 | `traceid` | Stable | v0.1.0 | trace_id 唯一真相源（Key/HeaderKey/NewID/NewIDWithLength/ContextWith/FromContext/FromSpanContext/SpanTraceFromContext + logx 提取器注册） |
| 根模块 | `hookotel` | Experimental | v0.6.0 | 通用 HTTP hook 观测适配（NewRecorder/Hook/HookFunc/Observer/StatusClass/ErrorType/ClassifyPath）——只有 hook、没有 RoundTripper 注入点的 HTTP SDK 的复用面，外部消费方为零 |
| gormotel | `.`（根包） | Experimental | v0.1.0 | GORM OTel 追踪插件（NewPlugin/GormOption），外部消费方为零 |
| redisotel | `.`（根包） | Experimental | v0.1.0 | go-redis OTel 插桩（InstrumentTracing），外部消费方为零 |

`since` 的口径 = **当前级别承诺的起点**（口径书第二节唯一公式）：该包最后一次
已公告 breaking 之后的下一个已发布版本；若自落地以来从未有过 breaking，则取
该包首次落地的已发布版本——最后一次 breaking 当版仍含破坏性变更，承诺自其后
的第一个发布版起。各模块台账（`api-lifecycle.yaml`）与本表逐条对齐，任一侧
变更必须同 PR 改另一侧。

Stable 承诺覆盖：导出符号的存在性、签名、文档化的可观测语义。不覆盖：未导出
符号、内部实现、日志/错误文案的逐字措辞（除非 godoc 明确将其声明为契约）。

本波无 Deprecated 包，也无已标 `// Deprecated:` 的导出符号；三份清单的
`symbols` 段均为空。

## 分级依据（可复算）

消费方口径：oekit 工作区内除 tracing 自身外的全部 git 仓，逐仓扫 HEAD 源码里
`github.com/oekit/tracing` 及其子包的 import（生产 import 与 `_test.go` 分列；
oekit BOM 仓 `matrix.go` 的元数据字符串不算 import）；计数单位 = 消费方仓数 +
import 文件数。同仓嵌套模块的自用不计外部下游。

- **根包 `.`**：3 个仓——生产 4 个 import 文件 + 测试 1 个（bootstrap/obs 1+1、
  hertz/health 1、kitex-examples client/server 2）。已公告 breaking：v0.2.0 删
  逐字节重复包 instrumentation/*、v0.3.4 重 Init 关闭对称化（可观测语义）、
  v0.5.0 gormotel/redisotel 拆嵌套模块（模块图）、v0.7.0 缺省传播器组合摘除
  OpenTracing 互操作项（**改默认值 + 改可观测语义**——上游 propagators/ot 已
  弃用、v1.48.0 终版；新增 `Config.OpenTracing` 开关可显式恢复 v0.6.x 组合，
  #266）、v0.9.0 彻底移除 OpenTracing 过渡开关（删除 `Config.OpenTracing`
  字段、`propagators/ot` 依赖与 `defaultPropagator` 分支，默认传播器固定为
  B3 + Baggage + TraceContext，**删导出字段**）；v0.5.1 仅 traceid additive、
  v0.6.0 新增 hookotel 子包（根包导出面未动）；v0.10.0 深修 HTTP 端点
  https:// 与 `Config.Insecure=true` 冲突构造期 fail-fast、端点守卫统一单条
  `url.Parse` 路径（合法历史输入保留）⇒ Stable，承诺自 v0.10.0 起。
- **traceid**：4 个仓——生产 3 仓 3 个 import 文件 + 测试 4 仓 7 个文件
  （hertz 1+1、middleware 1+2、network 1+3、httpx 0+1）。自 v0.1.0 首发以来
  零 breaking（v0.4.0 NewID/FromSpanContext、v0.5.1 NewIDWithLength/
  SpanTraceFromContext 均 additive）⇒ 有真实生产下游且判据面定型 ⇒ Stable，
  承诺自首次落地版 v0.1.0 起。
- **httpotel**：外部消费方 0 个仓；v0.2.0 已公告 breaking（删重复包
  instrumentation/httpotel + 包名 httpxotel → httpotel）后仅文档变更
  ⇒ Experimental，承诺自 v0.2.1 起。
- **hookotel**：外部消费方 0 个仓（本包随 v0.6.0 新立，下游 go-git-platform 尚未接入）
按「消费方为零默认 Experimental」规则定级，承诺自 v0.6.0 起。
  导出面自落地起零 breaking；`HookFunc` 是**别名**（denote 未命名 func 类型），
  底层类型与可赋值性不因起别名而改变。

- **gormotel `.`**：外部生产消费方 0 个仓（拆分时 grep 核实全矩阵零仓 import；
  测试消费仅父仓内部）。嵌套线 v0.1.0 首版、零 breaking；拆分前根模块线上的
  breaking（v0.2.0 删 WithoutServerAddress、v0.4.3 裸 Option → GormOption）
  已随拆分收口 ⇒ Experimental，承诺自嵌套线首版 v0.1.0 起。
- **redisotel `.`**：外部生产消费方 0 个仓（同上 grep 口径）。嵌套线 v0.1.0
  首版、零 breaking；拆分前 breaking（v0.2.0 删重复包 instrumentation/redis
  并更名）已随拆分收口 ⇒ Experimental，承诺自嵌套线首版 v0.1.0 起。

`since` 复算方法（根模块按顶层 tag 线）：

```sh
sha=$(git log --diff-filter=A --format=%H -- <包目录> | tail -1)
git tag --contains "$sha" --sort=v:refname | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | head -1
```

## 嵌套模块各自成册

`gormotel/` 与 `redisotel/` 自带 `go.mod`（module `github.com/oekit/tracing/gormotel`、
`.../redisotel`）与独立 tag 线（`gormotel/vX.Y.Z`、`redisotel/vX.Y.Z`），是
**独立模块**：根模块清单不登记它们的包，它们各自有 `api-lifecycle.yaml`，CI
对已建册的三个模块各跑一次门禁（判据按各自 `go.mod` 读 module 路径，
replacement 只允许指向本模块内的符号）。

嵌套模块 `tests/` 为纯测试模块（零生产 `.go` 文件）：无生产库包可登记，不成册、
CI 不对其跑门禁（门禁 `discover_packages` 对它返回空集，判无可登记对象）。

## 维护纪律

- 新增生产包 ⇒ 同步登记对应模块的 `api-lifecycle.yaml` + 在 package doc 加
  标记，否则 CI 的 API Lifecycle job 判红；
- 包定级变更（升/降级）⇒ 同步改清单、包注释标记与本文档；
- 退役导出符号 ⇒ 源码标 `// Deprecated:` 并在清单 `symbols:` 段登记
  since/remove/reason/replacement，到期未删即门禁红；
- **台账与本文档同 PR 改**：任一模块台账的 `since` 变更时，本文的承诺表必须
  同 PR 更新（registry#354 的教训：台账与汇总表劈叉即漂移）。
