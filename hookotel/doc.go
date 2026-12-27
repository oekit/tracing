// Package hookotel 为「只有 hook、没有 RoundTripper 注入点」的 HTTP SDK 提供
// 通用 OpenTelemetry 观测适配。
//
// # 定位（issue #253）
//
// 本仓既有的 [github.com/oekit/tracing/httpotel] 走 http.RoundTripper 注入点，
// 覆盖标准库 net/http 与 otelhttp。但另有一类 SDK **只暴露 hook**（请求前 /
// 响应后回调），没有 Transport 注入面——典型如 git 平台的 provider.Config
// 只有 Hooks 字段，没有 HTTPClient / Transport。这类 SDK 的观测适配此前
// 只能由每个消费方自己写：形状完全通用（一次请求的方法 / 路径 / 状态码 /
// 耗时 / 错误），却每仓一份，于是「低基数 path 怎么折叠」「错误怎么分类」
// 这类口径逐仓漂移。
//
// 本包把这段适配收成一处：**不依赖任何下游类型**（不 import 任何具体 SDK），
// 只依赖 OTel 的 metric API 与标准库。消费方把自己的 hook 适配到本包的
// Observer 即可，低基数折叠与错误分类由本包单源维护。
//
// # 与 httpotel 的分工
//
//   - [github.com/oekit/tracing/httpotel]：有 RoundTripper 注入点时用它——
//     span / 传播头注入由 otelhttp 全包处理；
//   - 本包：只有 hook 时用它——本包只产出**指标**（三件套 + 低基数属性），
//     不建 span、不注入传播头（hook 形态拿不到 span 生命周期，强行造 span
//     会得到「有始无终」的残缺 span）。
//
// 两包互补，不重叠：有 Transport 时不必再挂 hook 观测，反之亦然。
//
// # 消费方接入形状
//
// 下游 SDK 的响应 hook 底层类型通常是具名的 func 类型，例如：
//
//	type ResponseHook func(ctx context.Context, req *http.Request, resp *http.Response, duration time.Duration, err error)
//
// [Hook] 返回的是**未命名**函数类型（底层类型与上面完全一致），按 Go 的
// 赋值规则（至少一侧不是具名类型即可赋值），可以直接挂到下游的 hook 槽位：
//
//	hooks.Response = append(hooks.Response, hookotel.Hook(recorder, nil))
//
// 这样消费方**不需要**改动自己的 hook 类型定义，也就不需要为适配而改自己的
// 公共 API。
//
// # 低基数口径
//
// path 维度默认走 [ClassifyPath]（pathx 缺省启发式 + UUID 段折叠）：纯数字
// 段、hex 形态且长度 ≥7 的段与 UUID 形态段折叠成占位符，其余词段（仓库名
// 等）原样保留——词段正是运维要切的维度，一刀切折叠会把有用维度一起抹掉。
// 消费方可用 [Hook] 的 classify 参数接管分类口径（传 nil 即用缺省）。
//
// 错误维度分两层：statusClass（2xx/3xx/4xx/5xx 之类的有界分类）与 errorType
// （错误的有界分类）。两者都是**闭集**，不把 err.Error() 原文塞进标签——
// 错误原文含 ID / 路径片段时基数无界，是 metrics 被打爆的典型原因。
// 生命周期: Experimental
package hookotel
