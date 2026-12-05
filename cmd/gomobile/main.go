package main

import (
	"fmt"
	"os"
	"time"

	"gomobile/api"
	"gomobile/internal/model"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "demo":
		runCapabilityDemo(newDevice())
		runLifecycleDemo(newDevice())
	case "lifecycle":
		runLifecycleDemo(newDevice())
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: gomobile demo | gomobile lifecycle")
}

func newDevice() *api.Device {
	dev, err := api.New(api.DefaultOptions())
	if err != nil {
		fmt.Fprintln(os.Stderr, "init failed:", err)
		os.Exit(1)
	}
	return dev
}

// runCapabilityDemo 演示四块既有能力：权限状态机、桥接回包、通知排程、定位过滤。
func runCapabilityDemo(dev *api.Device) {
	executed := 0
	now, err := dev.Perms.Do("camera", func() error { executed++; return nil })
	fmt.Println("before grant:", now, "executed:", executed, "pending:", dev.Perms.Pending("camera"))
	dev.RequestPermission("camera", api.Granted)
	fmt.Println("after grant executed:", executed, "state:", dev.Perms.State("camera"))

	rep, err := dev.Call("vibrate", "short", func(id string) model.Reply {
		return model.Reply{ID: id, Payload: "ok"}
	})
	fmt.Println("bridge:", rep.Payload, "err:", err)

	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 6; i++ {
		_ = dev.Schedule("tip", base)
	}
	fmt.Println("notify queued:", dev.Notify.Len(), "sent:", dev.Notify.Drain(base))

	ok1, why1 := dev.Feed(api.Fix{Lat: 31.2, Lon: 121.5, AccuracyM: 10, AtMS: 1000})
	ok2, why2 := dev.Feed(api.Fix{Lat: 31.20001, Lon: 121.5, AccuracyM: 10, AtMS: 1500})
	fmt.Println("fix1:", ok1, why1, "fix2:", ok2, why2)
}

// runLifecycleDemo 用确定性时序复现“页面销毁后回调仍更新回收界面”的事故，
// 并展示判活机制对销毁与重建两种状态的区分：
//
//	销毁窗口完成的同代回调 -> ReasonDestroyed 丢弃；
//	重建后才完成的旧代回调 -> ReasonStale 丢弃，不排队、不补发；
//	新代回调             -> 判活通过，正常刷新新页面。
func runLifecycleDemo(dev *api.Device) {
	g := dev.Life
	fmt.Println("== 页面回调判活演示 ==")

	// 页面销毁时刻，集合中有 3 个仍可能完成的后台任务回调。
	tBridge := g.Register("bridge:vibrate")
	tPerm := g.Register("perm:camera")
	tLoc := g.Register("loc:fix")
	fmt.Printf("[lifecycle] 销毁时刻必须判活集合大小=%d（等于销毁后仍可能完成的异步任务数）\n",
		g.Outstanding())

	dev.Destroy()
	fmt.Println("[lifecycle] 页面已销毁 onDestroy，原生视图已回收")

	g.Fire(tBridge, func() {
		fmt.Println("[lifecycle] ERROR: 销毁后的桥接回调仍更新了界面")
	})
	g.Fire(tPerm, func() {
		fmt.Println("[lifecycle] ERROR: 销毁后的权限回调仍更新了界面")
	})
	fmt.Printf("[lifecycle] 销毁窗口迟到回调丢弃 destroyed=%d\n", g.Stats().DroppedDestroyed)

	epoch := dev.Recreate()
	fmt.Printf("[lifecycle] 页面已重建 onCreate，进入第 %d 代；旧代回调按 stale 丢弃且不补发\n", epoch)

	g.Fire(tLoc, func() {
		fmt.Println("[lifecycle] ERROR: 重建后的旧代定位回调被补发执行")
	})
	fmt.Printf("[lifecycle] 重建后旧代回调丢弃 stale=%d\n", g.Stats().DroppedStale)

	tFresh := g.Register("page2:bridge")
	ranFresh := false
	g.Fire(tFresh, func() {
		ranFresh = true
		fmt.Println("[lifecycle] 新页面代次回调判活通过，正常刷新界面")
	})
	st := g.Stats()
	fmt.Printf("[lifecycle] 汇总 executed=%d dropped_destroyed=%d dropped_stale=%d new_callback_ran=%v\n",
		st.Executed, st.DroppedDestroyed, st.DroppedStale, ranFresh)
	fmt.Println("[lifecycle] 结论：回调必须判活；销毁与重建两类失效分别计数，丢弃即终结，不触达界面、不补发")
}
