package api

import "testing"

func TestPushTwiceOpensOnce(t *testing.T) {
	s, err := NewStack(DefaultStackRules())
	if err != nil {
		t.Fatal(err)
	}
	if _, reused, err := s.Open("app://shop/item/42?id=42&from=push"); err != nil || reused {
		t.Fatalf("首次推送应新建：reused=%v err=%v", reused, err)
	}
	// 同一条推送被点两次：第二次应命中栈内复用，而不是再开一个详情页。
	if p, reused, err := s.Open("app://shop/item/42?id=42&from=push"); err != nil || !reused {
		t.Fatalf("二次推送应复用：reused=%v err=%v", reused, err)
	} else if s.Depth() != 1 || p.ID == "" {
		t.Fatalf("栈深应为 1，实为 %d", s.Depth())
	}
}

func TestDistinctItemsBothOpen(t *testing.T) {
	s, err := NewStack(DefaultStackRules())
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"app://shop/item/42?id=42", "app://shop/item/43?id=43"} {
		if _, reused, err := s.Open(raw); err != nil || reused {
			t.Fatalf("%s 应新建：reused=%v err=%v", raw, reused, err)
		}
	}
	if s.Depth() != 2 {
		t.Fatalf("不同商品应各开一页，实为 %d", s.Depth())
	}
}

func TestBackThenReopenIsNewInstance(t *testing.T) {
	s, err := NewStack(DefaultStackRules())
	if err != nil {
		t.Fatal(err)
	}
	p, _, _ := s.Open("app://shop/item/42?id=42")
	got, err := s.Back()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Params()) != 0 {
		t.Fatal("返回后参数应清空")
	}
	again, reused, err := s.Open("app://shop/item/42?id=42")
	if err != nil || reused || again.ID == p.ID {
		t.Fatalf("返回后同类链接应开新实例：reused=%v id=%s/%s", reused, again.ID, p.ID)
	}
}

func TestSourceOfOpenPage(t *testing.T) {
	s, err := NewStack(DefaultStackRules())
	if err != nil {
		t.Fatal(err)
	}
	p, _, _ := s.Open("app://shop/item/42?id=42&from=push")
	if raw, ok := s.SourceOf(p.ID); !ok || raw != "app://shop/item/42?id=42&from=push" {
		t.Fatalf("应反查到来源链接：%q ok=%v", raw, ok)
	}
}
