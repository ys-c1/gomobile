package api

import (
	"sync"
	"testing"

	"gomobile/internal/model"
)

// recycledView 模拟被原生层回收的页面视图：回收后任何 Render 都按
// “更新已回收界面”的崩溃模型 panic，用来让判活缺失在测试中显性化。
type recycledView struct {
	mu       sync.Mutex
	recycled bool
	updates  int
}

func (v *recycledView) Render(payload string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.recycled {
		panic("update recycled view: " + payload)
	}
	v.updates++
}

func (v *recycledView) Count() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.updates
}

func (v *recycledView) Recycle() {
	v.mu.Lock()
	v.recycled = true
	v.mu.Unlock()
}

// TestUnguardedCallbackHitsRecycledView 是对照组：不判活直接更新回收视图，
// 必然触发崩溃模型，说明事故机理与测试夹具本身有效。
func TestUnguardedCallbackHitsRecycledView(t *testing.T) {
	v := &recycledView{}
	v.Render("before")
	v.Recycle()

	crashed := false
	func() {
		defer func() {
			if recover() != nil {
				crashed = true
			}
		}()
		v.Render("after")
	}()
	if !crashed {
		t.Fatal("未判活的回调更新已回收视图应触发崩溃")
	}
	if got := v.Count(); got != 1 {
		t.Fatalf("回收前应只有 1 次有效更新，实为 %d", got)
	}
}

// TestDeviceLifecycleDestroyAndRecreate 端到端验证题目要求：
// 销毁窗口的同代回调按 destroyed 丢弃；重建后的旧代回调按 stale 丢弃且不补发；
// 新代回调正常触达新视图。
func TestDeviceLifecycleDestroyAndRecreate(t *testing.T) {
	d := newDev(t)
	oldView := &recycledView{}

	tBridge := d.Life.Register("bridge:vibrate")
	tPerm := d.Life.Register("perm:mic")
	tLoc := d.Life.Register("loc:fix")
	if got := d.MustCheckCount(); got != 3 {
		t.Fatalf("销毁前必须判活集合应为 3，实为 %d", got)
	}

	// 页面销毁、视图回收；此时三个后台任务都还没完成。
	d.Destroy()
	oldView.Recycle()

	// 两个任务在“已销毁、未重建”窗口完成。
	if d.FireLive(tBridge, func() { oldView.Render("vibrate-ok") }) {
		t.Fatal("销毁后的桥接回调应判死")
	}
	if d.FireLive(tPerm, func() { oldView.Render("mic-granted") }) {
		t.Fatal("销毁后的权限回调应判死")
	}
	if oldView.Count() != 0 {
		t.Fatalf("销毁后的回调不得触碰已回收视图，实际更新 %d 次", oldView.Count())
	}

	// 页面重建：旧代 tLoc 此刻才完成。
	newEpoch := d.Recreate()
	if newEpoch != 2 {
		t.Fatalf("重建后代次应为 2，实为 %d", newEpoch)
	}
	if d.FireLive(tLoc, func() { oldView.Render("fix") }) {
		t.Fatal("重建后的旧代回调必须丢弃")
	}
	if oldView.Count() != 0 {
		t.Fatal("旧页面的回调在重建后仍不得触达旧视图（更不能补发）")
	}

	// 新页面实例的回调正常执行，落到新视图。
	newView := &recycledView{}
	tFresh := d.Life.Register("page2:bridge")
	if !d.FireLive(tFresh, func() { newView.Render("fresh") }) {
		t.Fatal("新代回调应判活通过")
	}
	if newView.Count() != 1 {
		t.Fatalf("新视图应收到 1 次更新，实为 %d", newView.Count())
	}

	st := d.Life.Stats()
	if st.DroppedDestroyed != 2 || st.DroppedStale != 1 || st.Executed != 1 {
		t.Fatalf("判活统计不符：%+v", st)
	}
	drops := d.Life.Drops()
	if len(drops) != 3 {
		t.Fatalf("应有 3 条丢弃记录，实为 %d", len(drops))
	}
	var sawDestroyed, sawStale bool
	for _, dr := range drops {
		switch dr.Reason {
		case DropDestroyed:
			sawDestroyed = true
		case DropStale:
			sawStale = true
			if dr.Epoch != 1 || dr.Kind != "loc:fix" {
				t.Fatalf("stale 记录应保留旧代次与任务标识：%+v", dr)
			}
		}
	}
	if !sawDestroyed || !sawStale {
		t.Fatalf("丢弃记录必须能区分销毁与重建两类：%+v", drops)
	}
}

// TestMustCheckSetEqualsOutstandingTasks 验证集合基数恒等于
// “页面销毁后仍可能完成的异步任务数”：销毁瞬间 N 个在途任务 => 集合大小 N；
// 全部完成并判活结算后归 0，且全部按销毁丢弃。
func TestMustCheckSetEqualsOutstandingTasks(t *testing.T) {
	d := newDev(t)
	const n = 5
	tokens := make([]LifeToken, n)
	for i := range tokens {
		tokens[i] = d.Life.Register("task")
	}
	d.Destroy()
	if got := d.MustCheckCount(); got != n {
		t.Fatalf("销毁时刻集合大小应等于在途任务数 %d，实为 %d", n, got)
	}
	if snap := d.Life.Snapshot(); len(snap) != n {
		t.Fatalf("集合快照应有 %d 项，实为 %d", n, len(snap))
	}
	for _, tok := range tokens {
		if d.FireLive(tok, nil) {
			t.Fatal("销毁后结算应判死")
		}
	}
	if got := d.MustCheckCount(); got != 0 {
		t.Fatalf("全部完成后集合应为空，实为 %d", got)
	}
	if st := d.Life.Stats(); st.DroppedDestroyed != n {
		t.Fatalf("应全部按销毁丢弃 %d，统计 %+v", n, st)
	}
}

// TestPermCallbackGuardedOnDestroy 验证真实权限队列链路：
// 未知权限先排队；页面销毁后原生授权结果才到，排队的界面回调不得执行。
func TestPermCallbackGuardedOnDestroy(t *testing.T) {
	d := newDev(t)
	view := &recycledView{}
	uiUpdates := 0
	if now, err := d.Perms.Do("mic", func() error {
		uiUpdates++
		view.Render("mic")
		return nil
	}); now || err != nil {
		t.Fatalf("未知权限应排队：now=%v err=%v", now, err)
	}
	if d.Perms.Pending("mic") != 1 {
		t.Fatal("应有一条排队权限回调")
	}

	d.Destroy()
	view.Recycle()
	if !d.RequestPermission("mic", Granted) {
		t.Fatal("状态发生变化应返回 true")
	}
	if uiUpdates != 0 || view.Count() != 0 {
		t.Fatalf("销毁后到达的权限结果不得触发界面回调：uiUpdates=%d view=%d", uiUpdates, view.Count())
	}
	if st := d.Life.Stats(); st.DroppedDestroyed != 1 {
		t.Fatalf("权限回调应计入销毁丢弃 1 次：%+v", st)
	}
	if drops := d.Life.Drops(); len(drops) == 0 || drops[0].Kind != "perm:mic" {
		t.Fatalf("丢弃记录应标明权限任务：%+v", drops)
	}
}

// TestPermStaleCallbackDroppedAfterRecreate 验证重建场景下，旧页面排队的
// 权限结果在重建后到达时按 stale 丢弃、不补发；新页面的新权限回调正常。
func TestPermStaleCallbackDroppedAfterRecreate(t *testing.T) {
	d := newDev(t)
	oldView := &recycledView{}
	oldUpdates := 0
	if _, err := d.Perms.Do("camera", func() error {
		oldUpdates++
		oldView.Render("camera")
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	d.Destroy()
	d.Recreate() // 页面重建，判活器进入第二代
	oldView.Recycle()

	// 旧页面的相机授权结果此刻才从原生层回来。
	d.RequestPermission("camera", Granted)
	if oldUpdates != 0 || oldView.Count() != 0 {
		t.Fatalf("重建后的旧代权限回调必须丢弃且不补发：updates=%d view=%d", oldUpdates, oldView.Count())
	}
	if st := d.Life.Stats(); st.DroppedStale != 1 {
		t.Fatalf("应有 1 次重建过期丢弃：%+v", st)
	}

	// 新页面重新申请定位权限，授权后回调正常执行。
	newView := &recycledView{}
	newUpdates := 0
	if _, err := d.Perms.Do("location", func() error {
		newUpdates++
		newView.Render("location")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	d.RequestPermission("location", Granted)
	if newUpdates != 1 || newView.Count() != 1 {
		t.Fatalf("新代权限回调应正常执行：updates=%d view=%d", newUpdates, newView.Count())
	}
	if st := d.Life.Stats(); st.Executed != 1 || st.DroppedStale != 1 {
		t.Fatalf("新老代统计应分别为执行 1 / stale 1：%+v", st)
	}
}

// TestAsyncWrappedCallbackAfterDestroy 用释放屏障模拟“后台任务在销毁后完成”：
// 工作协程阻塞到主线程完成 Destroy 后才结束任务并触发判活闭包。
func TestAsyncWrappedCallbackAfterDestroy(t *testing.T) {
	d := newDev(t)
	view := &recycledView{}

	release := make(chan struct{})
	done := make(chan struct{})
	update := d.LiveCallback("background:save", func() { view.Render("saved") })
	go func() {
		<-release // 模拟后台任务仍在执行
		update()  // 任务完成，进入回调边界判活
		close(done)
	}()

	d.Destroy()
	view.Recycle()
	close(release) // 任务在页面销毁之后完成
	<-done

	if view.Count() != 0 {
		t.Fatalf("销毁后完成的后台回调不得更新回收视图，实际 %d 次", view.Count())
	}
	if st := d.Life.Stats(); st.DroppedDestroyed != 1 {
		t.Fatalf("应计 1 次销毁丢弃：%+v", st)
	}
}

// TestBridgeReplyCallbackGuardedAfterDestroy 把判活接到真实桥接回包链路上：
// Begin 登记在途请求，页面销毁后原生回包到达并解除 Wait，随后的界面回调判死。
func TestBridgeReplyCallbackGuardedAfterDestroy(t *testing.T) {
	d := newDev(t)
	view := &recycledView{}

	id, ch := d.Bridge.Begin()
	tok := d.Life.Register("bridge:" + id)

	d.Destroy()
	view.Recycle()

	if !d.Bridge.Deliver(model.Reply{ID: id, Payload: "vibrate-ok"}) {
		t.Fatal("回包应与在途请求配对成功")
	}
	r, err := d.Bridge.Wait(id, ch)
	if err != nil || r.Payload != "vibrate-ok" {
		t.Fatalf("桥接回包异常：reply=%+v err=%v", r, err)
	}

	// 回包之后、更新界面之前的判活边界。
	if d.FireLive(tok, func() { view.Render(r.Payload) }) {
		t.Fatal("桥接迟到回包驱动的界面回调应被判死")
	}
	if view.Count() != 0 {
		t.Fatal("桥接回包的界面更新不得触达已回收视图")
	}
}

// TestDeviceLifecycleNilSafety 确认未显式使用判活时既有调用路径不受影响，
// 且 Destroy/Recreate 在全新 Device 上可直接调用。
func TestDeviceLifecycleControls(t *testing.T) {
	d := newDev(t)
	if d.Life == nil || d.MustCheckCount() != 0 {
		t.Fatal("New 应自带判活器且初始集合为空")
	}
	d.Destroy()
	if d.Life.Phase() != LifeDestroyed {
		t.Fatal("Device.Destroy 应透传到判活器")
	}
	if epoch := d.Recreate(); epoch != 2 || d.Life.Phase() != LifeActive {
		t.Fatalf("Device.Recreate 应开启第二代存活：epoch=%d phase=%s", epoch, d.Life.Phase())
	}
}
