package deeplink

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)

func itemLink(id string) string { return fmt.Sprintf("app://shop/item/%s?from=push", id) }

// TestWarmStartReplacesIntent 是本次缺陷的回归测试：
// 同进程内先点第一条推送（商品 42），热启动再点第二条（商品 43），
// 当前意图必须是 43，而不是复用第一次的 42。
func TestWarmStartReplacesIntent(t *testing.T) {
	l := NewLauncher(DefaultFlowPolicy())

	r1, err := l.Accept(itemLink("42"), t0)
	if err != nil {
		t.Fatal(err)
	}
	if !r1.Intent.Cold || r1.Warm {
		t.Fatalf("第一次接收应判定为冷启动：%+v", r1.Intent)
	}
	if got := l.Target(); got != "shop/item/42" {
		t.Fatalf("首条推送目标不对：%s", got)
	}

	r2, err := l.Accept(itemLink("43"), t0.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if r2.Intent.Cold || !r2.Warm || r2.Intent.Seq != 2 {
		t.Fatalf("第二次接收应判定为热启动 seq=2：%+v", r2.Intent)
	}
	if got := l.Target(); got != "shop/item/43" {
		t.Fatalf("热启动第二条推送仍打开旧商品：target=%s", got)
	}
	cur := l.Current()
	if cur.Link.Params["from"] != "push" || cur.Raw != itemLink("43") {
		t.Fatalf("当前意图内容不是第二条深链：%+v", cur.Link)
	}
	if link, err := l.OpenLink(); err != nil || link.Path != "/item/43" {
		t.Fatalf("OpenLink 应给出第二条链路：link=%v err=%v", link, err)
	}
}

// TestColdStartFreshBoard 验证冷启动路径：新进程 = 新 Launcher，
// 只携带本次推送参数，打开结果必然正确。
func TestColdStartFreshBoard(t *testing.T) {
	for _, id := range []string{"42", "43", "44"} {
		l := NewLauncher(DefaultFlowPolicy())
		r, err := l.Accept(itemLink(id), t0)
		if err != nil {
			t.Fatal(err)
		}
		if !r.Intent.Cold || l.Target() != "shop/item/"+id {
			t.Fatalf("冷启动商品 %s 打开错误：cold=%v target=%s", id, r.Intent.Cold, l.Target())
		}
	}
}

// TestBadLinkKeepsLastGoodIntent 解析失败不得覆盖有效意图，也不得吞掉错误。
func TestBadLinkKeepsLastGoodIntent(t *testing.T) {
	l := NewLauncher(DefaultFlowPolicy())
	if _, err := l.Accept(itemLink("42"), t0); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Accept("not-a-link", t0); err == nil {
		t.Fatal("非法深链应返回错误")
	}
	if got := l.Target(); got != "shop/item/42" {
		t.Fatalf("非法接收后上一个有效意图被破坏：%s", got)
	}
	if l.Current().Seq != 1 {
		t.Fatal("失败的接收不应推进序号")
	}
}

// TestNonRebuildableFlowSurvivesWarmReplace 不可从服务端重建的本地草稿
// 在热启动整体替换意图后必须保留（全量覆盖不能清掉未完成流程）。
func TestNonRebuildableFlowSurvivesWarmReplace(t *testing.T) {
	l := NewLauncher(DefaultFlowPolicy())
	if _, err := l.Accept(itemLink("42"), t0); err != nil {
		t.Fatal(err)
	}
	if err := l.SaveFlow("draft.feedback", "希望支持深色模式", t0.Add(time.Second)); err != nil {
		t.Fatalf("不可重建草稿应允许保留：%v", err)
	}
	if _, err := l.Accept(itemLink("43"), t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	v, ok := l.FlowValue("draft.feedback")
	if !ok || v != "希望支持深色模式" {
		t.Fatalf("换意图后反馈草稿丢失或被改写：%q ok=%v", v, ok)
	}
	if l.FlowLen() != 1 {
		t.Fatalf("应只剩一个保留槽位，实为 %d", l.FlowLen())
	}
}

// TestRebuildableStateRejected 能从服务端重建的状态不进保留集：
// 边界由重建能力决定，而不是由“要不要跨启动”决定。
func TestRebuildableStateRejected(t *testing.T) {
	l := NewLauncher(DefaultFlowPolicy())
	if _, err := l.Accept(itemLink("42"), t0); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"session.auth", "cart", "order.progress"} {
		err := l.SaveFlow(key, "server-can-rebuild", t0)
		if err == nil || !strings.Contains(err.Error(), "服务端重建") {
			t.Fatalf("槽位 %s 应被拒绝保留，得到 err=%v", key, err)
		}
		if _, ok := l.Flow(key); ok {
			t.Fatalf("槽位 %s 不应落进本地保留表", key)
		}
	}
	keys := l.policy.RebuildableKeys()
	if len(keys) != 3 {
		t.Fatalf("应声明 3 个可重建槽位，实为 %v", keys)
	}
}

// TestUndeclaredSlotRejected 白名单之外的槽位默认不保留，圈定边界。
func TestUndeclaredSlotRejected(t *testing.T) {
	l := NewLauncher(DefaultFlowPolicy())
	if _, err := l.Accept(itemLink("42"), t0); err != nil {
		t.Fatal(err)
	}
	if err := l.SaveFlow("random.cache", "x", t0); err == nil {
		t.Fatal("未声明槽位应被白名单拒绝")
	}
}

// TestScopedDraftEvictedOnTargetSwitch 绑定旧商品的下单草稿在切到新商品时
// 必须被清退——保留状态不能成为旧意图复活的侧门。
func TestScopedDraftEvictedOnTargetSwitch(t *testing.T) {
	l := NewLauncher(DefaultFlowPolicy())
	r1, err := l.Accept(itemLink("42"), t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.SaveScopedFlow("draft.checkout", "备注：加急", t0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if slot, _ := l.Flow("draft.checkout"); slot.Scope != "shop/item/42" || slot.IntentSeq != r1.Intent.Seq {
		t.Fatalf("作用域/序号记录错误：%+v", slot)
	}

	r2, err := l.Accept(itemLink("43"), t0.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(r2.Evicted) != 1 || r2.Evicted[0] != "draft.checkout" {
		t.Fatalf("换品应清退 draft.checkout，实为 %v", r2.Evicted)
	}
	if _, ok := l.Flow("draft.checkout"); ok {
		t.Fatal("旧商品的绑定草稿应已清退")
	}
	// 导航目标只来自当前意图，与保留状态隔离。
	if got := l.Target(); got != "shop/item/43" {
		t.Fatalf("清退后导航目标错误：%s", got)
	}
	// 全局草稿不受作用域对账影响。
	if _, ok := l.Flow("draft.feedback"); ok {
		t.Fatal("全局槽位不应被目标切换清退")
	}
}

// TestScopedDraftKeptOnSameTarget 重复推送同一商品（热启动但目标未变）时，
// 绑定草稿应保留——保留集在“不引入旧目标”的前提下尽量少打扰未完成流程。
func TestScopedDraftKeptOnSameTarget(t *testing.T) {
	l := NewLauncher(DefaultFlowPolicy())
	if _, err := l.Accept(itemLink("42"), t0); err != nil {
		t.Fatal(err)
	}
	if err := l.SaveScopedFlow("draft.checkout", "备注：同城", t0); err != nil {
		t.Fatal(err)
	}
	r, err := l.Accept(itemLink("42"), t0.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Evicted) != 0 {
		t.Fatalf("同目标重复推送不应清退草稿：%v", r.Evicted)
	}
	if v, ok := l.FlowValue("draft.checkout"); !ok || v != "备注：同城" {
		t.Fatalf("同目标草稿应保留：%q ok=%v", v, ok)
	}
}

// TestFlowNeverMergedIntoParams 保留状态与意图参数是两个命名空间：
// 即便 flow 里存着旧商品链接，当前 Link.Params/Path 也不会被它改写。
func TestFlowNeverMergedIntoParams(t *testing.T) {
	l := NewLauncher(DefaultFlowPolicy())
	if _, err := l.Accept(itemLink("42"), t0); err != nil {
		t.Fatal(err)
	}
	if err := l.SaveFlow("draft.feedback", itemLink("42"), t0); err != nil {
		t.Fatal(err)
	}
	if err := l.SaveScopedFlow("draft.checkout", "old", t0); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Accept(itemLink("43"), t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	cur := l.Current().Link
	if cur.Path != "/item/43" {
		t.Fatalf("意图路径被保留状态污染：%s", cur.Path)
	}
	if _, leaked := cur.Params["draft.feedback"]; leaked {
		t.Fatal("流程状态泄漏进了深链参数")
	}
}

// TestPolicyWithSlotAndSnapshot 自定义策略与快照/删除/清空行为。
func TestPolicyWithSlotAndSnapshot(t *testing.T) {
	p := DefaultFlowPolicy().WithSlot("draft.search", SlotPolicy{})
	l := NewLauncher(p)
	if _, err := l.Accept(itemLink("42"), t0); err != nil {
		t.Fatal(err)
	}
	if err := l.SaveFlow("draft.search", "机械键盘", t0); err != nil {
		t.Fatal(err)
	}
	snap := l.FlowSnapshot()
	slotCopy := snap["draft.search"]
	slotCopy.Value = "被外部改写"
	snap["draft.search"] = slotCopy // 只改快照副本
	if v, _ := l.FlowValue("draft.search"); v != "机械键盘" {
		t.Fatalf("快照不应反映外部修改：%s", v)
	}
	if !l.DeleteFlow("draft.search") || l.FlowLen() != 0 {
		t.Fatal("删除槽位失败")
	}
	if err := l.SaveFlow("draft.feedback", "x", t0); err != nil {
		t.Fatal(err)
	}
	l.ClearFlow()
	if l.FlowLen() != 0 {
		t.Fatal("ClearFlow 后应为空")
	}
}

// TestLauncherConcurrent 并发接收与读写不应产生数据竞争。
func TestLauncherConcurrent(t *testing.T) {
	l := NewLauncher(DefaultFlowPolicy())
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprintf("%d", 40+i%5)
			_, _ = l.Accept(itemLink(id), t0.Add(time.Duration(i)*time.Second))
		}(i)
	}
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = l.Target()
			_ = l.FlowSnapshot()
			_ = l.Current()
		}()
	}
	wg.Wait()
	if l.Current() == nil || l.Target() == "" {
		t.Fatal("并发后当前意图为空")
	}
}

// legacyFirstWriter 复现修复前的热启动语义：进程缓存第一条意图，
// 之后的启动参数“首次写入后不再覆盖”（对应旧 Merge 的只补空键，
// 以及原生层热启动复用旧 Intent/旧启动参数）。
type legacyFirstWriter struct {
	first *Link
}

func (w *legacyFirstWriter) accept(raw string) (string, error) {
	link, err := Parse(raw)
	if err != nil {
		return "", err
	}
	if w.first == nil {
		w.first = link // 首次写入，后续一律忽略
	}
	return w.first.TargetKey(), nil
}

// replayCase 是一次“点第二条推送”的实测序列。
type replayCase struct {
	name  string
	push1 string
	push2 string
}

// coldWarmCorpus 按现场样本构成构造：10 次第二条推送中 6 次换品、4 次重复同品，
// 与实测“热启动错误占比六成、冷启动为零”的样本结构一致。
func coldWarmCorpus() []replayCase {
	pairs := [][2]string{
		{"42", "43"}, // 换品
		{"42", "42"}, // 重复
		{"43", "44"}, // 换品
		{"44", "44"}, // 重复
		{"42", "45"}, // 换品
		{"45", "43"}, // 换品
		{"43", "43"}, // 重复
		{"42", "44"}, // 换品
		{"44", "42"}, // 换品
		{"45", "45"}, // 重复
	}
	cases := make([]replayCase, 0, len(pairs))
	for i, p := range pairs {
		cases = append(cases, replayCase{
			name:  fmt.Sprintf("case%02d", i+1),
			push1: itemLink(p[0]),
			push2: itemLink(p[1]),
		})
	}
	return cases
}

// TestColdWarmOpenTable 用同一批序列分别走冷启动、旧热启动、修复后热启动，
// 输出并断言打开结果对照表：冷启动 0 错；旧热启动 6/10=60% 错；修复后 0 错。
func TestColdWarmOpenTable(t *testing.T) {
	cases := coldWarmCorpus()

	type row struct {
		name          string
		expected      string
		coldOpen      string
		coldBad       bool
		warmLegacy    string
		warmLegacyBad bool
		warmFixed     string
		warmFixedBad  bool
	}
	var rows []row
	var coldErr, legacyErr, fixedErr int

	for _, c := range cases {
		// 期望目标直接从第二条深链解析。
		wantLink, err := Parse(c.push2)
		if err != nil {
			t.Fatal(err)
		}
		want := wantLink.TargetKey()

		// 冷启动：每次点推送都是新进程，Board 只接收第二条。
		cold := NewLauncher(DefaultFlowPolicy())
		cr, err := cold.Accept(c.push2, t0)
		if err != nil {
			t.Fatal(err)
		}
		coldOpen := cr.Intent.Target()
		coldBad := coldOpen != want
		if coldBad {
			coldErr++
		}

		// 热启动-旧逻辑：同一进程先收第一条，第二条被首次写入逻辑吞掉。
		legacy := &legacyFirstWriter{}
		if _, err := legacy.accept(c.push1); err != nil {
			t.Fatal(err)
		}
		warmLegacy, err := legacy.accept(c.push2)
		if err != nil {
			t.Fatal(err)
		}
		warmLegacyBad := warmLegacy != want
		if warmLegacyBad {
			legacyErr++
		}

		// 热启动-修复后：同一 Launcher 两次 Accept，第二次整体覆盖。
		fixed := NewLauncher(DefaultFlowPolicy())
		if _, err := fixed.Accept(c.push1, t0); err != nil {
			t.Fatal(err)
		}
		fr, err := fixed.Accept(c.push2, t0.Add(time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		warmFixed := fr.Intent.Target()
		warmFixedBad := warmFixed != want
		if warmFixedBad {
			fixedErr++
		}

		rows = append(rows, row{
			name: c.name, expected: want,
			coldOpen: coldOpen, coldBad: coldBad,
			warmLegacy: warmLegacy, warmLegacyBad: warmLegacyBad,
			warmFixed: warmFixed, warmFixedBad: warmFixedBad,
		})
	}

	var b strings.Builder
	b.WriteString("\n| 用例 | 期望(第二条) | 冷启动打开 | 冷错 | 热启动·旧逻辑打开 | 旧逻辑错 | 热启动·修复打开 | 修复错 |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|\n")
	mark := func(bad bool) string {
		if bad {
			return "❌"
		}
		return "✅"
	}
	for _, r := range rows {
		b.WriteString(fmt.Sprintf("| %s | %s | %s | %s | %s | %s | %s | %s |\n",
			r.name, r.expected, r.coldOpen, mark(r.coldBad),
			r.warmLegacy, mark(r.warmLegacyBad), r.warmFixed, mark(r.warmFixedBad)))
	}
	b.WriteString(fmt.Sprintf("\n汇总：冷启动错误 %d/%d（%.0f%%）；热启动旧逻辑错误 %d/%d（%.0f%%）；热启动修复后错误 %d/%d（%.0f%%）\n",
		coldErr, len(cases), float64(coldErr)/float64(len(cases))*100,
		legacyErr, len(cases), float64(legacyErr)/float64(len(cases))*100,
		fixedErr, len(cases), float64(fixedErr)/float64(len(cases))*100))
	t.Log(b.String())

	if coldErr != 0 {
		t.Fatalf("冷启动应全部正确，错误 %d", coldErr)
	}
	if legacyErr != 6 {
		t.Fatalf("旧热启动语义应在 6/10 换品序列上出错（60%%），实为 %d", legacyErr)
	}
	if fixedErr != 0 {
		t.Fatalf("修复后热启动应全部正确，错误 %d", fixedErr)
	}
}
