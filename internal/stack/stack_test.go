package stack

import (
	"testing"

	"gomobile/internal/model"
)

func shopRules() Rules {
	return Rules{
		Prefixes: map[string][]string{
			"/item/":  {"id"},
			"/order/": {"orderId"},
			"/list":   {"page"},
		},
		Default: []string{"id"},
	}
}

func newStack(t *testing.T, rules Rules) *Stack {
	t.Helper()
	s, err := New(rules)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func mustOpen(t *testing.T, s *Stack, raw string) (*Page, bool) {
	t.Helper()
	p, reused, err := s.Open(raw)
	if err != nil {
		t.Fatal(err)
	}
	return p, reused
}

func TestSameKeyReuses(t *testing.T) {
	s := newStack(t, shopRules())
	p1, reused := mustOpen(t, s, "app://shop/item/42?id=42&from=push")
	if reused {
		t.Fatal("首次打开不应复用")
	}
	p2, reused := mustOpen(t, s, "app://shop/item/42?id=42&utm=c1")
	if !reused {
		t.Fatal("路由与关键参数相同应复用")
	}
	if p1.ID != p2.ID || s.Depth() != 1 {
		t.Fatalf("应复用同一实例：id=%s/%s depth=%d", p1.ID, p2.ID, s.Depth())
	}
}

func TestNonKeyParamDoesNotSplit(t *testing.T) {
	s := newStack(t, shopRules())
	mustOpen(t, s, "app://shop/item/42?id=42&from=push")
	_, reused := mustOpen(t, s, "app://shop/item/42?id=42&from=search")
	if !reused {
		t.Fatal("渠道参数不属于判定字段，不应另开页面")
	}
}

func TestKeyParamSplits(t *testing.T) {
	s := newStack(t, shopRules())
	p1, _ := mustOpen(t, s, "app://shop/item/42?id=42")
	p2, _ := mustOpen(t, s, "app://shop/item/43?id=43")
	if p1.ID == p2.ID || s.Depth() != 2 {
		t.Fatalf("关键参数不同应新建：depth=%d", s.Depth())
	}
}

func TestUnmatchedPathUsesDefault(t *testing.T) {
	s := newStack(t, Rules{Default: []string{"tab"}})
	mustOpen(t, s, "app://shop/home?tab=a")
	if _, reused := mustOpen(t, s, "app://shop/home?tab=b"); reused {
		t.Fatal("默认判定字段不同不应复用")
	}
}

func TestLongestPrefixWins(t *testing.T) {
	s := newStack(t, Rules{
		Prefixes: map[string][]string{
			"/item/":        {"id"},
			"/item/detail/": {"sku"},
		},
		Default: []string{"id"},
	})
	mustOpen(t, s, "app://shop/item/detail/1?sku=a&id=1")
	if _, reused := mustOpen(t, s, "app://shop/item/detail/1?sku=b&id=1"); reused {
		t.Fatal("更长的前缀应生效，sku 不同不应复用")
	}
	if _, reused := mustOpen(t, s, "app://shop/item/detail/1?sku=a&id=9"); !reused {
		t.Fatal("id 不在该前缀的判定字段内，应复用")
	}
}

func TestZeroRulesRejected(t *testing.T) {
	if _, err := New(Rules{}); err == nil || !errorsIs(err, model.ErrBadOption) {
		t.Fatalf("空规则只比路径会误合并，应拒绝，实为 %v", err)
	}
}

func TestBadRulesRejected(t *testing.T) {
	bad := []Rules{
		{Prefixes: map[string][]string{"/item/": {}}},
		{Prefixes: map[string][]string{"": {"id"}}},
		{Prefixes: map[string][]string{"/item/": {"id", "id"}}},
		{Prefixes: map[string][]string{"/item/": {""}}},
		{Default: []string{}},
		{},
	}
	for _, r := range bad {
		if _, err := New(r); err == nil || !errorsIs(err, model.ErrBadOption) {
			t.Fatalf("%+v 应被拒，实为 %v", r, err)
		}
	}
}

func TestReuseMovesToTop(t *testing.T) {
	s := newStack(t, shopRules())
	a, _ := mustOpen(t, s, "app://shop/item/42?id=42")
	b, _ := mustOpen(t, s, "app://shop/list?page=1")
	again, reused := mustOpen(t, s, "app://shop/item/42?id=42")
	if !reused || again.ID != a.ID {
		t.Fatal("应复用页 a")
	}
	if s.Top().ID != a.ID {
		t.Fatalf("栈顶应为复用的 a，实为 %s", s.Top().ID)
	}
	if s.Depth() != 2 {
		t.Fatalf("深度应保持 2，实为 %d", s.Depth())
	}
	_ = b
}

func TestBackClearsParams(t *testing.T) {
	s := newStack(t, shopRules())
	p, _ := mustOpen(t, s, "app://shop/item/42?id=42&from=push")
	got, err := s.Back()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Params()) != 0 {
		t.Fatalf("返回后参数应清空，实为 %v", got.Params())
	}
	if p.params != nil {
		t.Fatal("返回后不应再持有参数集合")
	}
	if s.Depth() != 0 {
		t.Fatalf("深度应为 0，实为 %d", s.Depth())
	}
	// 返回后再点同类链接，必须开出新实例，而不是命中旧页。
	next, reused := mustOpen(t, s, "app://shop/item/42?id=42")
	if reused || next.ID == p.ID {
		t.Fatal("返回后同类链接不应复用旧实例")
	}
}

func TestParamsRefCountReleased(t *testing.T) {
	s := newStack(t, shopRules())
	// 参数完全相同、路由不同：共用同一个参数集合。
	mustOpen(t, s, "app://shop/item/42?id=42")
	mustOpen(t, s, "app://shop/item/43?id=42")
	if got := s.pool.size(); got != 1 {
		t.Fatalf("参数集合应共用，实为 %d 个", got)
	}
	if got := s.pool.refs(); got != 2 {
		t.Fatalf("引用计数应为 2，实为 %d", got)
	}
	if _, err := s.Back(); err != nil {
		t.Fatal(err)
	}
	if got := s.pool.refs(); got != 1 {
		t.Fatalf("返回一页后引用计数应为 1，实为 %d", got)
	}
	if _, err := s.Back(); err != nil {
		t.Fatal(err)
	}
	if got := s.pool.size(); got != 0 {
		t.Fatalf("全部返回后参数集合应释放，实为 %d 个", got)
	}
}

func TestReuseRefCountStable(t *testing.T) {
	s := newStack(t, shopRules())
	mustOpen(t, s, "app://shop/item/42?id=42")
	for i := 0; i < 5; i++ {
		mustOpen(t, s, "app://shop/item/42?id=42")
	}
	if got := s.pool.refs(); got != 1 {
		t.Fatalf("反复复用引用计数应保持 1，实为 %d", got)
	}
}

func TestNoLeakAfterAllBack(t *testing.T) {
	s := newStack(t, shopRules())
	links := []string{
		"app://shop/item/42?id=42",
		"app://shop/item/42?id=43",
		"app://shop/item/43?id=43",
		"app://shop/list?page=1", "app://shop/list?page=2",
		"app://shop/home", "app://shop/help/faq", "app://shop/cart",
		"app://shop/order/70?orderId=70", "app://shop/order/71?orderId=71",
	}
	for _, raw := range links {
		mustOpen(t, s, raw)
	}
	if got := s.pool.size(); got != 7 {
		t.Fatalf("参数完全相同的页面共用集合，应剩 7 个，实为 %d", got)
	}
	for s.Depth() > 0 {
		if _, err := s.Back(); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.pool.size(); got != 0 {
		t.Fatalf("全部返回后不应泄漏参数集合，实为 %d", got)
	}
}

// TestPathOnlyMismergeRate 量化“只比路径”的代价：同一批推送里，
// 路径相同的不同页面会被并成一个。路径键把 10 次打开并成 8 个实例，
// 误合并占比 2/10；加入关键参数后 10 个实例，占比 0。
func TestPathOnlyMismergeRate(t *testing.T) {
	links := []string{
		"app://shop/item/42?id=42",
		"app://shop/item/42?id=43",
		"app://shop/item/43?id=43",
		"app://shop/list?page=1",
		"app://shop/list?page=2",
		"app://shop/home",
		"app://shop/help/faq",
		"app://shop/cart",
		"app://shop/order/70?orderId=70",
		"app://shop/order/71?orderId=71",
	}
	distinct := func(keys []string) int {
		seen := map[string]bool{}
		for _, k := range keys {
			seen[k] = true
		}
		return len(seen)
	}
	pathKeys := make([]string, 0, len(links))
	keyKeys := make([]string, 0, len(links))
	rules := shopRules()
	for _, raw := range links {
		l, err := parseForTest(raw)
		if err != nil {
			t.Fatal(err)
		}
		pathKeys = append(pathKeys, l.Host+l.Path)
		keyKeys = append(keyKeys, instanceKey(l, rules.KeyParams(l.Path)))
	}
	pathMerged := len(links) - distinct(pathKeys)
	keyMerged := len(links) - distinct(keyKeys)
	if pathMerged != 2 {
		t.Fatalf("路径键应误合并 2 个，实为 %d", pathMerged)
	}
	if ratio := float64(pathMerged) / float64(len(links)); ratio != 0.2 {
		t.Fatalf("误合并占比应为 0.2，实为 %v", ratio)
	}
	if keyMerged != 0 {
		t.Fatalf("路径加关键参数不应误合并，实为 %d", keyMerged)
	}
}

func TestSourceReachBack(t *testing.T) {
	s := newStack(t, shopRules())
	p, _ := mustOpen(t, s, "app://shop/item/42?id=42&from=push")
	if raw, ok := s.SourceOf(p.ID); !ok || raw != "app://shop/item/42?id=42&from=push" {
		t.Fatalf("应能反查来源：%q ok=%v", raw, ok)
	}
	mustOpen(t, s, "app://shop/item/42?id=42&from=search")
	if p.Source != "app://shop/item/42?id=42&from=search" {
		t.Fatalf("复用后来源应更新为最近链接，实为 %q", p.Source)
	}
	if p.Origin != "app://shop/item/42?id=42&from=push" {
		t.Fatalf("首次来源应保留，实为 %q", p.Origin)
	}
	got, err := s.Back()
	if err != nil {
		t.Fatal(err)
	}
	if got.Source != "app://shop/item/42?id=42&from=search" {
		t.Fatalf("返回的页面仍应带来源，实为 %q", got.Source)
	}
	if raw, ok := s.SourceOf(p.ID); ok {
		t.Fatalf("已返回页面不应继续保留反查记录：%q", raw)
	}
}

func TestOpenLinkWithNoParams(t *testing.T) {
	s := newStack(t, shopRules())
	p, _ := mustOpen(t, s, "app://shop/item/42")
	if p.Params()["id"] != "" {
		t.Fatalf("缺失的判定字段按空值处理，实为 %q", p.Params()["id"])
	}
	if _, reused := mustOpen(t, s, "app://shop/item/42?id="); !reused {
		t.Fatal("缺失与空值的判定字段应同键")
	}
}

func TestOpenRejectsBadLink(t *testing.T) {
	s := newStack(t, shopRules())
	if _, _, err := s.Open("no-scheme"); err == nil {
		t.Fatal("非法链接应报错")
	} else if !errorsIs(err, model.ErrBadOption) {
		t.Fatalf("应返回 ErrBadOption，实为 %v", err)
	}
	if s.Depth() != 0 || s.pool.size() != 0 {
		t.Fatal("非法链接不应改动栈或参数池")
	}
}

func TestBackEmpty(t *testing.T) {
	s := newStack(t, shopRules())
	if _, err := s.Back(); err == nil || !errorsIs(err, ErrEmptyStack) {
		t.Fatalf("空栈返回应报 ErrEmptyStack，实为 %v", err)
	}
}
