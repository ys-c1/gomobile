package deeplink

import (
	"testing"
)

func TestNormalizeDomain(t *testing.T) {
	cases := map[string]string{
		"shop.example.com":                                "shop.example.com",
		"  Shop.Example.COM  ":                            "shop.example.com",
		"https://Shop.Example.com:8443/item/42?from=push": "shop.example.com",
		"shop.example.com.":                               "shop.example.com",
		"*.shop.example.com":                              "shop.example.com",
		"app://shop.example.com/path":                     "shop.example.com",
		"":                                                "",
	}
	for in, want := range cases {
		if got := NormalizeDomain(in); got != want {
			t.Errorf("NormalizeDomain(%q) = %q， want %q", in, got, want)
		}
	}
}

func TestCoverageExactMatchAndDedup(t *testing.T) {
	cov := NewCoverage("Shop.Example.COM", "shop.example.com", "help.example.com.")
	if cov.Len() != 2 {
		t.Fatalf("大小写/末尾点归一化后应去重为 2 个域名，实为 %d", cov.Len())
	}
	if !cov.Covers("https://shop.example.com/a/b") {
		t.Fatal("归一化后的域名应命中已校验集合")
	}
	if cov.Covers("HELP.EXAMPLE.COM") != true {
		t.Fatal("大写域名应命中")
	}
	if cov.Covers("evil.example.com") {
		t.Fatal("未登记域名不应命中（精确匹配，不做后缀泛化）")
	}
	if cov.Covers("example.com") {
		t.Fatal("子域名已校验不代表根域已校验")
	}
	want := []string{"help.example.com", "shop.example.com"}
	got := cov.Domains()
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("域名清单应有序且为 %v，实为 %v", want, got)
	}

	var nilCov *Coverage
	if nilCov.Covers("shop.example.com") {
		t.Fatal("nil 覆盖表应视为未覆盖")
	}
	var zero Coverage
	if zero.Covers("shop.example.com") {
		t.Fatal("零值 Coverage 应可用且视为空集合")
	}
	zero.Add("new.example.com")
	if !zero.Covers("new.example.com") || zero.Len() != 1 {
		t.Fatal("零值 Coverage 应可 Add")
	}
}

func TestRequiredVerifyFiles(t *testing.T) {
	files := RequiredVerifyFiles("Shop.Example.com")
	if len(files) != 3 {
		t.Fatalf("每个域名应给出 iOS 两路径 + Android 一份共 3 个文件，实为 %d", len(files))
	}
	seen := map[string]bool{}
	for _, f := range files {
		if f.Domain != "shop.example.com" {
			t.Fatalf("文件域名应归一化：%+v", f)
		}
		if f.URL != "https://shop.example.com"+f.Path {
			t.Fatalf("URL 与路径不一致：%+v", f)
		}
		seen[f.Path] = true
	}
	if !seen[IOSAssociatedDomainsPath] || !seen[IOSLegacyAASAPath] || !seen[AndroidAssetLinksPath] {
		t.Fatalf("缺少标准校验文件路径：%v", seen)
	}
}

func TestLinkURLForms(t *testing.T) {
	l, err := Parse("app://shop/item/42?from=push")
	if err != nil {
		t.Fatal(err)
	}
	if got := l.SchemeURL(); got != "app://shop/item/42?from=push" {
		t.Fatalf("scheme 形态重建不对：%s", got)
	}
	if got := l.UniversalURL(); got != "https://shop/item/42?from=push" {
		t.Fatalf("通用链接形态不对：%s", got)
	}

	// 多参数按 key 排序，保证重建确定性。
	l2, err := Parse("app://shop/p?b=2&a=1")
	if err != nil {
		t.Fatal(err)
	}
	if got := l2.SchemeURL(); got != "app://shop/p?a=1&b=2" {
		t.Fatalf("参数应按 key 排序编码，实为 %s", got)
	}
	if IsCustomScheme("APP") != true || IsCustomScheme("https") != false || IsCustomScheme("") != false {
		t.Fatal("自定义 scheme 判定不对")
	}
}
