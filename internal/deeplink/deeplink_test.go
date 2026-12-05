package deeplink

import "testing"

func TestParseOK(t *testing.T) {
	l, err := Parse("app://shop/item/42?from=push")
	if err != nil {
		t.Fatal(err)
	}
	if l.Host != "shop" || l.Path != "/item/42" || l.Params["from"] != "push" {
		t.Fatalf("解析不对：%+v", l)
	}
	if l.Fallback != "https://shop/item/42" {
		t.Fatalf("回退地址不对：%s", l.Fallback)
	}
}

func TestParseReject(t *testing.T) {
	for _, raw := range []string{"", "no-scheme", "app://"} {
		if _, err := Parse(raw); err == nil {
			t.Fatalf("%q 应报错", raw)
		}
	}
}

func TestMergeKeepsExisting(t *testing.T) {
	l, _ := Parse("app://shop/item/42?from=push")
	l.Merge(map[string]string{"from": "other", "utm": "c1"})
	if l.Params["from"] != "push" || l.Params["utm"] != "c1" {
		t.Fatalf("合并不对：%v", l.Params)
	}
}

func TestNeedLogin(t *testing.T) {
	l, _ := Parse("app://shop/help/faq")
	if l.NeedLogin([]string{"/help"}) {
		t.Fatal("白名单内不需要登录")
	}
	if !l.NeedLogin([]string{"/order"}) {
		t.Fatal("白名单外需要登录")
	}
}
