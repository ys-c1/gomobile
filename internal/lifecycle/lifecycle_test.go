package lifecycle

import (
	"sync"
	"testing"
)

// TestRegisterSetIsTheMustCheckCollection 验证“必须判活的回调集合”就是
// 所有已登记未结算的异步任务，基数随登记增长、随结算收缩。
func TestRegisterSetIsTheMustCheckCollection(t *testing.T) {
	g := New()
	if g.Epoch() != 1 || g.Phase() != PhaseActive {
		t.Fatalf("新判活器应为第一代存活，实为 epoch=%d phase=%s", g.Epoch(), g.Phase())
	}
	if n := g.Outstanding(); n != 0 {
		t.Fatalf("初始集合应为空，实为 %d", n)
	}

	t1 := g.Register("bridge:vibrate")
	t2 := g.Register("perm:mic")
	t3 := g.Register("loc:fix")
	if t1.Epoch() != 1 || t2.ID() != 2 || t3.ID() != 3 {
		t.Fatalf("令牌编号/代次不对：%+v %+v %+v", t1, t2, t3)
	}
	if n := g.Outstanding(); n != 3 {
		t.Fatalf("三个在途任务时集合基数应为 3，实为 %d", n)
	}
	snap := g.Snapshot()
	if len(snap) != 3 || snap[0].Kind != "bridge:vibrate" || snap[2].Kind != "loc:fix" {
		t.Fatalf("集合快照内容/顺序不对：%+v", snap)
	}
	if st := g.Stats(); st.Registered != 3 {
		t.Fatalf("累计登记应为 3，实为 %d", st.Registered)
	}

	// 结算一个后，集合收缩。
	if !g.Fire(t1, nil) {
		t.Fatal("存活代回调应判活通过")
	}
	if n := g.Outstanding(); n != 2 {
		t.Fatalf("结算后集合基数应为 2，实为 %d", n)
	}
}

// TestFireRunsCallbackWhileAlive 验证存活时回调体恰好执行一次。
func TestFireRunsCallbackWhileAlive(t *testing.T) {
	g := New()
	tok := g.Register("ui:update")
	ran := 0
	if ok := g.Fire(tok, func() { ran++ }); !ok {
		t.Fatal("存活页面的回调应执行")
	}
	if ran != 1 {
		t.Fatalf("回调体应执行一次，实为 %d", ran)
	}
	if g.Outstanding() != 0 {
		t.Fatal("结算后登记应移出集合")
	}
	st := g.Stats()
	if st.Executed != 1 || st.Dropped != 0 {
		t.Fatalf("统计不对：%+v", st)
	}
}

// TestDestroyDropsCurrentGenerationCallback 验证页面销毁后、重建前完成的
// 同代回调按 ReasonDestroyed 丢弃，回调体不执行。
func TestDestroyDropsCurrentGenerationCallback(t *testing.T) {
	g := New()
	tok := g.Register("background:save")
	g.Destroy()
	if g.Phase() != PhaseDestroyed {
		t.Fatal("Destroy 后阶段应为 destroyed")
	}
	if live, reason := g.Check(tok); live || reason != ReasonDestroyed {
		t.Fatalf("销毁后同代令牌应判死且原因为 destroyed，实为 live=%v reason=%s", live, reason)
	}

	ran := false
	if ok := g.Fire(tok, func() { ran = true }); ok {
		t.Fatal("销毁后的回调不应执行")
	}
	if ran {
		t.Fatal("丢弃的回调体不得被调用")
	}
	st := g.Stats()
	if st.Dropped != 1 || st.DroppedDestroyed != 1 || st.DroppedStale != 0 {
		t.Fatalf("销毁丢弃统计不对：%+v", st)
	}
	drops := g.Drops()
	if len(drops) != 1 || drops[0].Reason != ReasonDestroyed || drops[0].Kind != "background:save" {
		t.Fatalf("丢弃记录不对：%+v", drops)
	}
	// Destroy 幂等。
	g.Destroy()
	if g.Phase() != PhaseDestroyed {
		t.Fatal("重复 Destroy 应保持 destroyed")
	}
}

// TestRecreateDropsStaleCallbackWithoutReplay 验证重建后旧代回调按
// ReasonStale 丢弃；新代回调正常；不存在任何补发路径。
func TestRecreateDropsStaleCallbackWithoutReplay(t *testing.T) {
	g := New()
	old := g.Register("old-page:bridge")

	newEpoch := g.Recreate()
	if newEpoch != 2 || g.Epoch() != 2 || g.Phase() != PhaseActive {
		t.Fatalf("重建后应为第二代存活，实为 epoch=%d phase=%s", g.Epoch(), g.Phase())
	}
	if live, reason := g.Check(old); live || reason != ReasonStale {
		t.Fatalf("旧代令牌应判为 stale-recreated，实为 live=%v reason=%s", live, reason)
	}

	oldRan := 0
	if ok := g.Fire(old, func() { oldRan++ }); ok {
		t.Fatal("重建后的旧代回调必须丢弃")
	}
	if oldRan != 0 {
		t.Fatal("旧页面回调不得在新页面上执行（不补发）")
	}

	// 新页面自己的回调正常执行。
	fresh := g.Register("new-page:bridge")
	freshRan := 0
	if ok := g.Fire(fresh, func() { freshRan++ }); !ok {
		t.Fatal("新代回调应正常判活执行")
	}
	if freshRan != 1 {
		t.Fatalf("新代回调应执行一次，实为 %d", freshRan)
	}

	st := g.Stats()
	if st.DroppedStale != 1 || st.Executed != 1 || st.Dropped != 1 {
		t.Fatalf("重建场景统计不对：%+v", st)
	}
	// 丢弃记录只含元数据，且原因可区分两类失效。
	if d := g.Drops(); len(d) != 1 || d[0].Reason != ReasonStale || d[0].Epoch != 1 {
		t.Fatalf("stale 丢弃记录不对：%+v", d)
	}
}

// TestVerdictDistinguishesDestroyThenRecreate 证明同一个旧令牌在
// “已销毁未重建”时是 Destroyed，在“重建之后”是 Stale——判活必须区分两种状态。
func TestVerdictDistinguishesDestroyThenRecreate(t *testing.T) {
	g := New()
	tok := g.Register("task")

	g.Destroy()
	if _, r := g.Check(tok); r != ReasonDestroyed {
		t.Fatalf("销毁窗口内应判 Destroyed，实为 %s", r)
	}

	g.Recreate()
	if _, r := g.Check(tok); r != ReasonStale {
		t.Fatalf("重建后同一令牌应改判 Stale，实为 %s", r)
	}
}

// TestLateCompletionInDestroyWindowIsDestroyed 覆盖先销毁、任务在销毁窗口
// 完成（尚未重建）的一类回调。
func TestLateCompletionInDestroyWindowIsDestroyed(t *testing.T) {
	g := New()
	tok := g.Register("task")
	g.Destroy()
	if ok := g.Fire(tok, func() { t.Fatal("不应执行") }); ok {
		t.Fatal("应丢弃")
	}
	if st := g.Stats(); st.DroppedDestroyed != 1 {
		t.Fatalf("应为销毁丢弃 1 次：%+v", st)
	}
}

// TestDoubleFireIsUnknown 验证重复结算按无效令牌处理，回调体只可能由首次触发。
func TestDoubleFireIsUnknown(t *testing.T) {
	g := New()
	tok := g.Register("task")
	calls := 0
	g.Fire(tok, func() { calls++ })
	if ok := g.Fire(tok, func() { calls++ }); ok {
		t.Fatal("重复 Fire 不应再次判活通过")
	}
	if calls != 1 {
		t.Fatalf("回调体应只执行一次，实为 %d", calls)
	}
	st := g.Stats()
	if st.Executed != 1 || st.DroppedUnknown != 1 {
		t.Fatalf("重复结算统计不对：%+v", st)
	}
}

// TestWrapClosureLifecycle 验证 Wrap 产出的完成闭包在两种生命周期下的行为。
func TestWrapClosureLifecycle(t *testing.T) {
	g := New()

	liveCalls := 0
	doneLive := g.Wrap("wrap:live", func() { liveCalls++ })
	if g.Outstanding() != 1 {
		t.Fatal("Wrap 登记后集合应为 1")
	}
	doneLive()
	if liveCalls != 1 {
		t.Fatalf("存活闭包应执行回调，calls=%d", liveCalls)
	}

	deadCalls := 0
	doneDead := g.Wrap("wrap:dead", func() { deadCalls++ })
	g.Destroy()
	doneDead()
	if deadCalls != 0 {
		t.Fatal("销毁后的 Wrap 闭包不得执行回调")
	}
	if g.Stats().DroppedDestroyed != 1 {
		t.Fatalf("应有一次销毁丢弃：%+v", g.Stats())
	}

	staleCalls := 0
	doneStale := g.Wrap("wrap:stale", func() { staleCalls++ })
	g.Recreate()
	doneStale()
	if staleCalls != 0 {
		t.Fatal("重建后的旧 Wrap 闭包不得执行回调，也不得补发")
	}
	if g.Stats().DroppedStale != 1 {
		t.Fatalf("应有一次重建过期丢弃：%+v", g.Stats())
	}
}

// TestDropLogRingBounded 验证丢弃记录环形缓冲有上限且保留最新记录。
func TestDropLogRingBounded(t *testing.T) {
	g := New()
	for i := 0; i < dropLogCap+50; i++ {
		tok := g.Register("no-op")
		g.Destroy() // 保持 destroyed；当前代令牌全部按销毁丢弃
		g.Fire(tok, nil)
	}
	drops := g.Drops()
	if len(drops) != dropLogCap {
		t.Fatalf("丢弃日志应截断到 %d，实为 %d", dropLogCap, len(drops))
	}
}

// TestConcurrentActiveFires 并发登记+结算，配合 -race 验证线程安全与计数一致。
func TestConcurrentActiveFires(t *testing.T) {
	g := New()
	const n = 200
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer wg.Done()
			tok := g.Register("concurrent")
			g.Fire(tok, func() {})
		}()
	}
	wg.Wait()
	if g.Outstanding() != 0 {
		t.Fatalf("全部结算后集合应为空，实为 %d", g.Outstanding())
	}
	st := g.Stats()
	if st.Registered != n || st.Executed != n || st.Dropped != 0 {
		t.Fatalf("并发存活场景统计不对：%+v", st)
	}
}

// TestConcurrentDestroyStorm 先登记大批任务再销毁，并发完成回调，
// 所有回调都必须被丢弃且分类计数守恒。
func TestConcurrentDestroyStorm(t *testing.T) {
	g := New()
	const n = 300
	tokens := make([]Token, n)
	for i := range tokens {
		tokens[i] = g.Register("storm")
	}
	g.Destroy()
	var wg sync.WaitGroup
	wg.Add(n)
	for _, tok := range tokens {
		go func(tk Token) {
			defer wg.Done()
			g.Fire(tk, func() { t.Error("销毁风暴中的回调不得执行") })
		}(tok)
	}
	wg.Wait()
	st := g.Stats()
	if st.Dropped != n || st.DroppedDestroyed != n {
		t.Fatalf("销毁风暴应全部按销毁丢弃：%+v", st)
	}
	if g.Outstanding() != 0 {
		t.Fatal("所有任务结算后集合应为空")
	}
}

// TestConcurrentRecreateStorm 登记旧代任务后重建，并发完成，全部按 stale 丢弃。
func TestConcurrentRecreateStorm(t *testing.T) {
	g := New()
	const n = 300
	tokens := make([]Token, n)
	for i := range tokens {
		tokens[i] = g.Register("old")
	}
	g.Recreate()
	var wg sync.WaitGroup
	wg.Add(n)
	for _, tok := range tokens {
		go func(tk Token) {
			defer wg.Done()
			g.Fire(tk, func() { t.Error("重建后的旧代回调不得执行/补发") })
		}(tok)
	}
	wg.Wait()
	st := g.Stats()
	if st.DroppedStale != n || st.Dropped != n {
		t.Fatalf("重建风暴应全部按 stale 丢弃：%+v", st)
	}
}
