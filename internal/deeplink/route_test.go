package deeplink

import (
	"errors"
	"net/url"
	"testing"

	"gomobile/internal/model"
)

func TestNormalizePath(t *testing.T) {
	cases := map[string]string{
		"":             "/",
		"item/42":      "/item/42",
		"/item/42/":    "/item/42",
		"/a//b/./c":    "/a/b/c",
		"/a/../b":      "/b",
		"/":            "/",
		"  /item/42  ": "/item/42",
	}
	for in, want := range cases {
		if got := normalizePath(in); got != want {
			t.Errorf("normalizePath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRouteTableIdentityAndMapping(t *testing.T) {
	// value 留空 => 同路径；显式 value => 网页侧映射路径。
	rt, err := NewRouteTable("https://shop.example.com/", map[string]string{
		"/item/42":        "",
		"item/99/":        "/item/99", // key 规范化后命中
		"/legacy/item/42": "/item/42", // 旧路径映射到新网页路径
	})
	if err != nil {
		t.Fatal(err)
	}
	if rt.Origin() != "https://shop.example.com" {
		t.Fatalf("基址末尾斜杠应裁掉：%q", rt.Origin())
	}
	if rt.Size() != 3 {
		t.Fatalf("路由条数应为 3，实为 %d", rt.Size())
	}

	if wp, ok := rt.Lookup("/item/42"); !ok || wp != "/item/42" {
		t.Fatalf("同路径路由查询错误：wp=%q ok=%v", wp, ok)
	}
	if !rt.SamePath("/item/42") {
		t.Fatal("/item/42 应判定为路径一致")
	}
	if wp, ok := rt.Lookup("/legacy/item/42"); !ok || wp != "/item/42" {
		t.Fatalf("映射路由查询错误：wp=%q ok=%v", wp, ok)
	}
	if rt.SamePath("/legacy/item/42") {
		t.Fatal("旧路径映射到不同网页路径，不应判定为同路径一致")
	}
	if _, ok := rt.Lookup("/order/7"); ok {
		t.Fatal("未登记路径不应命中")
	}
}

func TestRouteTableWebURL(t *testing.T) {
	rt, err := NewRouteTable("https://shop.example.com/h5", map[string]string{
		"/item/42": "",
	})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := rt.WebURL("/item/42", "shop", map[string]string{
		"from": "push",
		"q":    "a b&c",
	})
	if !ok {
		t.Fatal("已登记路由应能构造网页地址")
	}
	u, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme != "https" || u.Host != "shop.example.com" || u.Path != "/h5/item/42" {
		t.Fatalf("网页地址主体不对：%+v (raw=%s)", u, got)
	}
	// 查询参数必须完整保留并正确转义。
	if u.Query().Get("from") != "push" || u.Query().Get("q") != "a b&c" {
		t.Fatalf("查询参数丢失或转义错误：%s", u.RawQuery)
	}

	// 未登记路由：返回 false，调用方不得用首页顶替。
	if _, ok := rt.WebURL("/order/9", "shop", nil); ok {
		t.Fatal("未登记路由不应给出网页地址")
	}

	// 未配置基址时沿用深链 host，与包级 Fallback 约定一致。
	plain, err := NewRouteTable("", map[string]string{"/help/faq": ""})
	if err != nil {
		t.Fatal(err)
	}
	got2, ok := plain.WebURL("/help/faq", "shop", map[string]string{"utm": "c1"})
	if !ok || got2 != "https://shop/help/faq?utm=c1" {
		t.Fatalf("无基址时应拼 https://<host><path>?params，得到 %q ok=%v", got2, ok)
	}
}

func TestRouteTableConsistencyRate(t *testing.T) {
	rt, err := NewRouteTable("https://shop.example.com", map[string]string{
		"/item/42":        "",
		"/help/faq":       "/help/faq",
		"/legacy/item/42": "/item/42",
	})
	if err != nil {
		t.Fatal(err)
	}
	// 3 条样本：两条严格同路径，一条映射到异路径；未登记路径不计一致。
	rate := rt.ConsistencyRate([]string{"/item/42", "/help/faq", "/legacy/item/42", "/order/9"})
	if got, want := rate, 0.5; got != want {
		t.Fatalf("路径一致率应为 0.5，实为 %v", got)
	}
	if rt.ConsistencyRate(nil) != 0 {
		t.Fatal("空样本一致率应为 0")
	}
	var nilTable *RouteTable
	if nilTable.ConsistencyRate([]string{"/x"}) != 0 {
		t.Fatal("nil 路由表一致率应为 0")
	}
}

func TestNewRouteTableRejectsBadOrigin(t *testing.T) {
	for _, origin := range []string{"not-an-origin", "ftp://x.com", "https://", "://bad"} {
		if _, err := NewRouteTable(origin, nil); !errors.Is(err, model.ErrBadOption) {
			t.Fatalf("非法基址 %q 应包装 ErrBadOption，得到 %v", origin, err)
		}
	}
	// 空基址合法（退回深链 host 约定）。
	if _, err := NewRouteTable("", nil); err != nil {
		t.Fatalf("空基址应合法：%v", err)
	}
}
