package api

import (
	"sync/atomic"
	"testing"
	"time"

	"gomobile/internal/model"
	"gomobile/internal/thread"
)

func newDev(t *testing.T) *Device {
	t.Helper()
	d, err := New(DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestPermQueueThenGrant(t *testing.T) {
	d := newDev(t)
	ran := 0
	if now, _ := d.Perms.Do("mic", func() error { ran++; return nil }); now {
		t.Fatal("未知状态下不应立即执行")
	}
	if d.Perms.Pending("mic") != 1 {
		t.Fatalf("应有一条排队，实为 %d", d.Perms.Pending("mic"))
	}
	d.RequestPermission("mic", Granted)
	if ran != 1 {
		t.Fatalf("授权后应执行一次，实为 %d", ran)
	}
}

func TestBridgeTimeout(t *testing.T) {
	d := newDev(t)
	d.Opt.BridgeTimeoutMS = 10
	d.Bridge = NewCallerForTest(10 * time.Millisecond)
	if _, err := d.Call("no-reply", "", nil); err == nil {
		t.Fatal("无回包应超时")
	}
}

func TestNotifyQuietAndCap(t *testing.T) {
	d := newDev(t)
	quiet := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC)
	if err := d.Schedule("x", quiet); err == nil {
		t.Fatal("免打扰时段应被拒")
	}
	day := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 10; i++ {
		_ = d.Schedule("y", day)
	}
	if got := d.Notify.Drain(day, nil); got != d.Opt.NotifyPerMin {
		t.Fatalf("每分钟上限应为 %d，实为 %d", d.Opt.NotifyPerMin, got)
	}
}

func TestLocFilters(t *testing.T) {
	d := newDev(t)
	if ok, _ := d.Loc.ShouldEmit(Fix{Lat: 31, Lon: 121, AccuracyM: 10, AtMS: 0}); !ok {
		t.Fatal("首个点应上报")
	}
	if ok, why := d.Loc.ShouldEmit(Fix{Lat: 31, Lon: 121, AccuracyM: 10, AtMS: 100}); ok || why != "interval" {
		t.Fatalf("间隔不足应被拦：ok=%v why=%s", ok, why)
	}
	if ok, why := d.Loc.ShouldEmit(Fix{Lat: 31.000001, Lon: 121, AccuracyM: 10, AtMS: 5000}); ok || why != "distance" {
		t.Fatalf("位移不足应被拦：ok=%v why=%s", ok, why)
	}
	_ = model.ErrBadOption
}

// waitIdle 轮询等待主线程队列排空。
func waitIdle(t *testing.T, l *thread.Loop) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for l.QueueLen() > 0 {
		if time.Now().After(deadline) {
			t.Fatalf("主线程队列未在时限内排空，剩余 %d", l.QueueLen())
		}
		time.Sleep(time.Millisecond)
	}
}

func newMainDev(t *testing.T) (*Device, *thread.Loop) {
	t.Helper()
	l := thread.NewLoop(thread.Config{Capacity: 32})
	t.Cleanup(func() { _ = l.Close() })
	d, err := NewWithMain(DefaultOptions(), l)
	if err != nil {
		t.Fatal(err)
	}
	return d, l
}

// newBlockableDev 建带阻塞任务的设备；阻塞任务由调用方保证释放，
// 因此不注册 Close 清理，避免断言失败时 Close 死等。
func newBlockableDev(t *testing.T) (*Device, *thread.Loop) {
	t.Helper()
	l := thread.NewLoop(thread.Config{Capacity: 32})
	d, err := NewWithMain(DefaultOptions(), l)
	if err != nil {
		t.Fatal(err)
	}
	return d, l
}

func TestMainThreadPermAndBridge(t *testing.T) {
	d, l := newMainDev(t)

	// 触点 1：授权 waiter 回主线程。
	var granted int32
	if now, _ := d.Perms.Do("camera", func() error {
		atomic.AddInt32(&granted, 1)
		return nil
	}); now {
		t.Fatal("未知状态应排队")
	}
	d.RequestPermission("camera", Granted)
	waitIdle(t, l)
	if atomic.LoadInt32(&granted) != 1 {
		t.Fatal("授权 waiter 应在主线程执行一次")
	}

	// 触点 2：异步桥接的结果回调回主线程。
	done := make(chan model.Reply, 1)
	id := d.CallAsync("vibrate", "short", func(r model.Reply, err error) {
		if err != nil {
			t.Errorf("回调不应带错: %v", err)
		}
		done <- r
	})
	if err := d.Bridge.Deliver(model.Reply{ID: id, Payload: "ok"}); err != nil {
		t.Fatalf("回包派发到主线程失败: %v", err)
	}
	select {
	case r := <-done:
		if r.Payload != "ok" {
			t.Fatalf("回包内容不对: %s", r.Payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("异步桥接回调超时")
	}
}

func TestMainThreadNotify(t *testing.T) {
	d, l := newMainDev(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		_ = d.Schedule("tip", now)
	}
	var seen int32
	n := d.Drain(now, func(Item) { atomic.AddInt32(&seen, 1) })
	waitIdle(t, l)
	if n != 3 || atomic.LoadInt32(&seen) != 3 {
		t.Fatalf("3 条通知应逐条在主线程回调，drain=%d seen=%d", n, seen)
	}
}

func TestMainThreadLocCoalescing(t *testing.T) {
	d, l := newBlockableDev(t)
	// 用满队列阻塞消费者，制造真实的"排队中折叠"窗口。
	release := make(chan struct{})
	started := make(chan struct{})
	_ = l.Post(func() { close(started); <-release })
	<-started

	var callbacks int32
	points := []Fix{
		{Lat: 31.20, Lon: 121.5, AccuracyM: 10, AtMS: 1000},
		{Lat: 31.21, Lon: 121.5, AccuracyM: 10, AtMS: 2500},
		{Lat: 31.22, Lon: 121.5, AccuracyM: 10, AtMS: 4000},
	}
	for _, f := range points {
		f := f
		if err := d.Feed(f, func(Fix) { atomic.AddInt32(&callbacks, 1) }); err != nil {
			t.Fatal(err)
		}
	}
	// 三个高频有效点同 key，队列里只占一个槽（阻塞任务已出队执行，不计 QueueLen）。
	if got := l.QueueLen(); got != 1 {
		t.Fatalf("合并后队列长度应为 1（仅合并定位任务），实为 %d", got)
	}
	close(release)
	waitIdle(t, l)
	if atomic.LoadInt32(&callbacks) != 1 {
		t.Fatalf("高频定位应折叠为 1 次界面回调，实为 %d", callbacks)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestMainThreadDeeplink(t *testing.T) {
	d, l := newMainDev(t)
	navigated := make(chan *Link, 1)
	link, err := d.OpenLink("app://shop/item/42?from=push", func(lk *Link) { navigated <- lk })
	if err != nil {
		t.Fatal(err)
	}
	if link.Fallback != "https://shop/item/42" {
		t.Fatalf("回退地址不对: %s", link.Fallback)
	}
	waitIdle(t, l)
	select {
	case lk := <-navigated:
		if lk.Host != "shop" || lk.Path != "/item/42" {
			t.Fatalf("跳转目标不对: %+v", lk)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("深链跳转回调超时")
	}
}

func TestMainQueueFullObservable(t *testing.T) {
	l := thread.NewLoop(thread.Config{Capacity: 1})
	d, err := NewWithMain(DefaultOptions(), l)
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	started := make(chan struct{})
	_ = l.Post(func() { close(started); <-release })
	<-started
	if err := l.Post(func() {}); err != nil { // 占满唯一空闲槽
		t.Fatal(err)
	}
	// 普通通知派发在满队列时显式失败：返回 0，通知留在队列、计入 dropped，
	// 而不是静默丢失或回退到调用线程。用白天时间避开免打扰时段。
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	if err := d.Schedule("x", now); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	before := l.Dropped()
	n := d.Drain(now, func(Item) {})
	if n != 0 || d.Notify.Len() != 1 || l.Dropped() != before+1 {
		t.Fatalf("满队列应拒绝派发且通知留队，n=%d queued=%d dropped=%d→%d",
			n, d.Notify.Len(), before, l.Dropped())
	}
	close(release)
	waitIdle(t, l)
	// 队列腾出后重发成功。
	if n := d.Drain(now, func(Item) {}); n != 1 {
		t.Fatalf("腾出后应补发成功，实为 %d", n)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
}
