package hookotel

import (
	"context"
	"net/http"
	"time"
)

// HookFunc 是响应 hook 的函数类型。
//
// **别名**（= 而非定义型）：它 denote 的就是那个未命名的 func 类型，
// 因此下游可以把它直接赋给自己的**具名** hook 类型（Go 的赋值规则要求
// 「至少一侧不是具名类型」）——见 [Hook]。
//
// 之所以要写成别名而不是直接展开成未命名 func 类型：golangci-lint 的
// bodyclose 判据会把「返回类型里字面出现 *http.Response 的函数」的**调用点**
// 判红（它在追「谁拿到了响应体却没关」）——于是本包的每一个消费方（以及
// 本包自己的用例）都会在 hookotel.Hook(...) 这一行被误报。别名让声明里
// 不再字面出现 *http.Response，判据不再误报，而**底层类型与可赋值性完全不变**
// （别名不是新类型，只是给同一个类型起了个名字）。
type HookFunc = func(context.Context, *http.Request, *http.Response, time.Duration, error)

// Hook 返回一个可直接挂到下游 HTTP SDK 响应 hook 槽位上的回调。
//
// # 为什么返回**未命名**函数类型
//
// 下游 SDK 的响应 hook 通常是**具名**函数类型，例如：
//
//	type ResponseHook func(ctx context.Context, req *http.Request, resp *http.Response, duration time.Duration, err error)
//
// Go 的赋值规则是「**至少一侧不是具名类型**即可直接赋值」⇒ 本函数返回
// 未命名的 func 类型（底层类型与上面逐字一致），消费方**不需要**改自己的
// 公共 hook 类型定义，就能直接挂上：
//
//	hooks.Response = append(hooks.Response, hookotel.Hook(recorder, nil))
//
// 若本函数返回的是具名类型（如 hookotel.ResponseHook），消费方就得把
// 自己的 hook 类型改成别名或做显式转换——那就是本包要消灭的「适配税」。
//
// # classify 参数
//
// classify 决定 path 维度的低基数口径：收到请求、返回**已分类**的 path
// 模板（进标签的值）。传 nil 即用缺省的 [ClassifyPath]
// （纯数字段、hex 形态且长度 >=7 的段与 UUID 形态段折叠，其余词段原样保留）。
//
// 消费方自建分类器时**必须**自己保证低基数——把 ID 原样塞进标签会让
// metrics 序列爆炸；本包不替自定义口径做基数检查（它无法判断某个消费方
// 的「有意义词段」到底是词还是 ID）。
//
// # 观测口径
//
//   - path 取 req.URL.Path（**不含** query：query 参数是另一个独立的
//     基数爆炸面，归调用方自己决定）；
//   - status 取 resp.StatusCode（resp 为 nil 时记 0）；
//   - 错误原样传给 observer，由 observer 侧做有界分类（[ErrorType]）。
//
// 并发安全：返回值无状态，可安全并发调用。
func Hook(observer Observer, classify func(*http.Request) string) HookFunc {
	return func(_ context.Context, req *http.Request, resp *http.Response, duration time.Duration, err error) {
		if observer == nil {
			return
		}
		observer.ObserveRequest(methodOf(req), classifyPath(req, classify), statusOf(resp), duration, err)
	}
}

// classifyPath 按给定口径（缺省 [ClassifyPath]）产出低基数 path 模板。
func classifyPath(req *http.Request, classify func(*http.Request) string) string {
	if req == nil {
		return "/"
	}
	if classify != nil {
		if p := classify(req); p != "" {
			return p
		}
	}
	return ClassifyPath(pathOf(req))
}

// statusOf 从响应对象取状态码；响应为空时返回 0（归 unknown 类）。
func statusOf(resp *http.Response) int {
	if resp == nil {
		return 0
	}
	return resp.StatusCode
}

// methodOf 从请求对象取方法；请求为空时返回空串。
func methodOf(req *http.Request) string {
	if req == nil {
		return ""
	}
	return req.Method
}

// pathOf 从请求对象取 path；请求为空时返回 /。
func pathOf(req *http.Request) string {
	if req == nil || req.URL == nil {
		return "/"
	}
	return req.URL.Path
}
