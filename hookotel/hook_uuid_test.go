package hookotel

import (
	"context"
	"net/http"
	"testing"
	"time"
)

// TestClassifyPath_UUIDFolded 钉住 tracing#331：缺省 ClassifyPath 折叠 UUID
// 形态段，避免 UUID 主键 API 把对象 ID 原文塞进 url.template 标签。
func TestClassifyPath_UUIDFolded(t *testing.T) {
	cases := []struct {
		name string
		path string
		want string
	}{
		{"uuid lower", "/orders/550e8400-e29b-41d4-a716-446655440000/items", "/orders/{id}/items"},
		{"uuid second value", "/orders/6ba7b810-9dad-11d1-80b4-00c04fd430c8/items", "/orders/{id}/items"},
		{"uuid upper", "/orders/550E8400-E29B-41D4-A716-446655440000/items", "/orders/{id}/items"},
		{"numeric control", "/orders/12345/items", "/orders/{id}/items"},
		{"hex>=7 folded", "/repos/octocat/hello/commits/abcdef1", "/repos/octocat/hello/commits/{id}"},
		{"invalid uuid length kept", "/orders/550e8400-e29b-41d4-a716-44665544000/items", "/orders/550e8400-e29b-41d4-a716-44665544000/items"},
		{"word segment kept", "/repos/octocat/hello/pulls", "/repos/octocat/hello/pulls"},
		{"empty path", "", "/"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyPath(tc.path); got != tc.want {
				t.Errorf("ClassifyPath(%q) = %q, want %q", tc.path, got, tc.want)
			}
		})
	}
}

// TestHookNilClassifyFoldsUUID 钉住 Hook(recorder, nil) 生产缺省路径同样折叠
// UUID 段：不同 UUID 订单请求落到同一模板。
func TestHookNilClassifyFoldsUUID(t *testing.T) {
	c := &collector{}
	hook := Hook(c, nil)
	for _, u := range []string{
		"https://example.com/orders/550e8400-e29b-41d4-a716-446655440000/items",
		"https://example.com/orders/6ba7b810-9dad-11d1-80b4-00c04fd430c8/items",
	} {
		req := mustRequest(t, "GET", u)
		hook(context.Background(), req, &http.Response{StatusCode: 200, Body: http.NoBody}, time.Second, nil)
	}
	recs := c.all()
	if len(recs) != 2 {
		t.Fatalf("期望 2 条观测，实际 %d 条", len(recs))
	}
	for i, rec := range recs {
		if rec.path != "/orders/{id}/items" {
			t.Errorf("观测 %d path = %q，期望 /orders/{id}/items", i, rec.path)
		}
	}
}
