package hookotel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
)

// namedHook 复刻下游 SDK 的**具名**响应 hook 类型（形状逐字同 go-git-platform
// 的 transport.ResponseHook）。
//
// 本测试的要点正是它：Hook 返回的未命名 func 类型必须能**直接赋值**给这个
// 具名类型——若本包改成返回具名类型，下游就得改自己的公共 API 才能接入，
// 适配就白做了。
type namedHook func(ctx context.Context, req *http.Request, resp *http.Response, duration time.Duration, err error)

// collector 是测试用的 Observer 替身，记录每次观测。
type collector struct {
	mu   sync.Mutex
	recs []record
}

type record struct {
	method   string
	path     string
	status   int
	duration time.Duration
	err      error
}

func (c *collector) ObserveRequest(method, path string, status int, duration time.Duration, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.recs = append(c.recs, record{method: method, path: path, status: status, duration: duration, err: err})
}

func (c *collector) all() []record {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]record(nil), c.recs...)
}

// TestHookAssignableToNamedType 钉住「未命名函数类型可直接赋给下游具名类型」
// 这条接线契约（#253 的核心收益：下游不需要改自己的公共 hook 类型）。
func TestHookAssignableToNamedType(t *testing.T) {
	c := &collector{}
	hook := Hook(c, nil)

	// 编译期断言：未命名 func 类型 → 具名类型，赋值成立。
	// （显式转换保留「底层类型逐字一致」的证据；直接赋值亦有同效，
	//  但静态检查会判它冗余。）
	h := namedHook(hook)
	if h == nil {
		t.Fatal("Hook 返回 nil")
	}

	req := mustRequest(t, "GET", "https://example.com/repos/o/r/pulls/42/files")
	resp := &http.Response{StatusCode: 200, Body: http.NoBody}
	h(context.Background(), req, resp, 12*time.Millisecond, nil)

	recs := c.all()
	if len(recs) != 1 {
		t.Fatalf("期望 1 条观测，实际 %d 条", len(recs))
	}
	if recs[0].method != "GET" {
		t.Errorf("method = %q，期望 GET", recs[0].method)
	}
	if recs[0].status != 200 {
		t.Errorf("status = %d，期望 200", recs[0].status)
	}
	if recs[0].duration != 12*time.Millisecond {
		t.Errorf("duration = %v，期望 12ms", recs[0].duration)
	}
}

// TestHookClassifyPathLowCardinality 钉住低基数口径：数字段折叠、词段保留。
func TestHookClassifyPathLowCardinality(t *testing.T) {
	c := &collector{}
	hook := Hook(c, nil)

	req := mustRequest(t, "GET", "https://example.com/repos/octocat/hello/pulls/42/files")
	hook(context.Background(), req, &http.Response{StatusCode: 200, Body: http.NoBody}, time.Second, nil)

	recs := c.all()
	if len(recs) != 1 {
		t.Fatalf("期望 1 条观测，实际 %d 条", len(recs))
	}
	got := recs[0].path
	// 数字段折叠成占位符，仓库名等词段保留。
	if got != "/repos/octocat/hello/pulls/{id}/files" {
		t.Errorf("path = %q，期望 /repos/octocat/hello/pulls/{id}/files", got)
	}
}

// TestHookCustomClassifier 钉住自定义分类口径接管缺省口径。
func TestHookCustomClassifier(t *testing.T) {
	c := &collector{}
	hook := Hook(c, func(req *http.Request) string {
		return "custom/template"
	})

	req := mustRequest(t, "GET", "https://example.com/repos/o/r/pulls/42/files")
	hook(context.Background(), req, &http.Response{StatusCode: 200, Body: http.NoBody}, time.Second, nil)

	recs := c.all()
	if len(recs) != 1 {
		t.Fatalf("期望 1 条观测，实际 %d 条", len(recs))
	}
	if recs[0].path != "custom/template" {
		t.Errorf("path = %q，期望 custom/template", recs[0].path)
	}
}

// TestHookNilRequestAndResponse 钉住空入参不 panic（防御：hook 可能被 SDK
// 以空请求/空响应调用）。
func TestHookNilRequestAndResponse(t *testing.T) {
	c := &collector{}
	hook := Hook(c, nil)

	hook(context.Background(), nil, nil, 0, errors.New("boom"))

	recs := c.all()
	if len(recs) != 1 {
		t.Fatalf("期望 1 条观测，实际 %d 条", len(recs))
	}
	if recs[0].method != "" {
		t.Errorf("method = %q，期望空串", recs[0].method)
	}
	if recs[0].path != "/" {
		t.Errorf("path = %q，期望 /", recs[0].path)
	}
	if recs[0].status != 0 {
		t.Errorf("status = %d，期望 0", recs[0].status)
	}
}

// TestHookNilObserver 钉住 observer 为 nil 时静默返回（不 panic）。
func TestHookNilObserver(t *testing.T) {
	hook := Hook(nil, nil)
	req := mustRequest(t, "GET", "https://example.com/x")
	hook(context.Background(), req, &http.Response{StatusCode: 200, Body: http.NoBody}, time.Second, nil)
}

// TestNewRecorderNilMeter 钉住 nil meter 在构造期 fail-fast。
func TestNewRecorderNilMeter(t *testing.T) {
	if _, err := NewRecorder(nil); err == nil {
		t.Fatal("nil meter 必须在构造期报错（否则观测静默丢弃）")
	}
}

// TestRecorderObserves 钉住 Recorder 走 Observer 接口记满三件套。
//
// 用 noop meter 验证「构造成功 + 观测不 panic + 属性齐」；指标的取值语义
// 由 sdk/metric 的 manual reader 单独钉（见 TestRecorderMetricValues）。
func TestRecorderObserves(t *testing.T) {
	rec, err := NewRecorder(noop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	var observer Observer = rec

	observer.ObserveRequest("GET", "/repos/o/r", 200, 5*time.Millisecond, nil)
	observer.ObserveRequest("GET", "/repos/o/r", 404, 1*time.Millisecond, nil)
	observer.ObserveRequest("GET", "/repos/o/r", 0, 2*time.Millisecond, errors.New("dial failed"))
}

// TestStatusClassBounded 钉住状态码分类是闭集（标签基数有界）。
func TestStatusClassBounded(t *testing.T) {
	cases := []struct {
		status int
		want   string
	}{
		{100, "1xx"},
		{200, "2xx"},
		{301, "3xx"},
		{404, "4xx"},
		{503, "5xx"},
		{0, "unknown"},
		{99, "unknown"},
		{600, "unknown"},
		{-1, "unknown"},
	}
	for _, tc := range cases {
		if got := StatusClass(tc.status); got != tc.want {
			t.Errorf("StatusClass(%d) = %q，期望 %q", tc.status, got, tc.want)
		}
	}
}

// TestErrorTypeBounded 钉住错误分类是闭集且不含错误原文。
func TestErrorTypeBounded(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"无错误", nil, ""},
		{"超时", context.DeadlineExceeded, "timeout"},
		{"取消", context.Canceled, "canceled"},
		{"包装超时", fmt.Errorf("外层: %w", context.DeadlineExceeded), "timeout"},
		{"包装取消", fmt.Errorf("外层: %w", context.Canceled), "canceled"},
		{"普通错误", errors.New("boom"), "other"},
	}
	for _, tc := range cases {
		if got := ErrorType(tc.err); got != tc.want {
			t.Errorf("%s: ErrorType = %q，期望 %q", tc.name, got, tc.want)
		}
	}
}

// TestErrorTypeNetworkError 钉住 net.Error 走 network/timeout 分类。
func TestErrorTypeNetworkError(t *testing.T) {
	timeoutErr := &net.DNSError{Err: "i/o timeout", IsTimeout: true}
	if got := ErrorType(timeoutErr); got != "timeout" {
		t.Errorf("超时 net.Error: ErrorType = %q，期望 timeout", got)
	}
	netErr := &net.OpError{Op: "dial", Err: errors.New("refused")}
	if got := ErrorType(netErr); got != "network" {
		t.Errorf("普通 net.Error: ErrorType = %q，期望 network", got)
	}
}

// TestErrorTypeNoRawMessage 钉住错误原文不进分类值（基数防护）。
func TestErrorTypeNoRawMessage(t *testing.T) {
	raw := errors.New("failed to fetch /repos/o/r/pulls/1234567890/files")
	got := ErrorType(raw)
	if got != "other" {
		t.Errorf("ErrorType = %q，期望 other", got)
	}
	if got == raw.Error() {
		t.Error("错误原文不得作为分类值（标签基数无界）")
	}
}

// TestAttributesAlwaysFiveKeys 钉住属性集合恒为五个键（缺省值也带）。
func TestAttributesAlwaysFiveKeys(t *testing.T) {
	attrs := attributes("", "", 0, nil)
	if len(attrs) != 5 {
		t.Fatalf("属性数 = %d，期望 5（恒定包含，缺失填缺省）", len(attrs))
	}
	want := map[string]string{
		AttrMethod:      "",
		AttrURLTemplate: "",
		AttrStatusClass: "unknown",
		AttrErrorType:   "",
	}
	got := map[string]string{}
	for _, kv := range attrs {
		got[string(kv.Key)] = kv.Value.AsString()
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("属性 %s = %q，期望 %q", k, got[k], w)
		}
	}
	// status_code 是数值属性（不在上面的字符串表里）。
	found := false
	for _, kv := range attrs {
		if string(kv.Key) == AttrStatusCode {
			found = true
			if kv.Value.AsInt64() != 0 {
				t.Errorf("status_code = %d，期望 0", kv.Value.AsInt64())
			}
		}
	}
	if !found {
		t.Error("缺 status_code 属性")
	}
}

// TestAttributeKeysAreBounded 钉住属性名集合是常量（不随输入变化）。
func TestAttributeKeysAreBounded(t *testing.T) {
	attrs := attributes("POST", "/x", 500, errors.New("e"))
	keys := map[string]bool{}
	for _, kv := range attrs {
		keys[string(kv.Key)] = true
	}
	for _, want := range []string{AttrMethod, AttrURLTemplate, AttrStatusCode, AttrStatusClass, AttrErrorType} {
		if !keys[want] {
			t.Errorf("缺属性 %s", want)
		}
	}
	if len(keys) != 5 {
		t.Errorf("属性键数 = %d，期望 5", len(keys))
	}
}

// TestClassifyPathReuse 钉住导出的 ClassifyPath 与内部口径一致。
func TestClassifyPathReuse(t *testing.T) {
	if got := ClassifyPath("/repos/o/r/pulls/42"); got != "/repos/o/r/pulls/{id}" {
		t.Errorf("ClassifyPath = %q，期望 /repos/o/r/pulls/{id}", got)
	}
}

// TestRecorderConcurrentObserve 钉住并发观测安全（观测点在请求热路径上）。
func TestRecorderConcurrentObserve(t *testing.T) {
	rec, err := NewRecorder(noop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatalf("NewRecorder: %v", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rec.ObserveRequest("GET", "/x", 200, time.Duration(i)*time.Millisecond, nil)
		}(i)
	}
	wg.Wait()
}

// mustRequest 造一个请求对象。
func mustRequest(t *testing.T, method, rawURL string) *http.Request {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	return &http.Request{Method: method, URL: u}
}

// 编译期断言：Recorder 满足 Observer。
var _ Observer = (*Recorder)(nil)

// 编译期断言：Hook 返回的未命名 func 类型可赋给具名类型（见
// TestHookAssignableToNamedType 的运行期断言；此处再钉一次编译期事实）。
var _ namedHook = Hook(nil, nil)

// metric 包被引用（确保 import 不被优化掉时的类型检查覆盖到）。
var _ metric.Meter
