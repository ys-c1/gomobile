package main

import (
	"fmt"
	"os"
	"time"

	"gomobile/api"
	"gomobile/internal/model"
	"gomobile/internal/thread"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: gomobile demo")
		os.Exit(2)
	}
	// 真机路径：所有触碰界面的回调经同一个主线程队列串行执行。
	mainLoop := thread.NewLoop(thread.Config{Capacity: 32})
	defer mainLoop.Close()

	dev, err := api.NewWithMain(api.DefaultOptions(), mainLoop)
	if err != nil {
		fmt.Fprintln(os.Stderr, "init failed:", err)
		os.Exit(1)
	}

	executed := 0
	now, err := dev.Perms.Do("camera", func() error { executed++; return nil })
	fmt.Println("before grant:", now, "executed:", executed, "pending:", dev.Perms.Pending("camera"))
	dev.RequestPermission("camera", api.Granted) // waiter 已派发到主线程
	waitIdle(mainLoop)
	fmt.Println("after grant executed:", executed, "state:", dev.Perms.State("camera"))

	rep, err := dev.Call("vibrate", "short", func(id string) model.Reply {
		return model.Reply{ID: id, Payload: "ok"}
	})
	fmt.Println("bridge:", rep.Payload, "err:", err)

	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 6; i++ {
		_ = dev.Schedule("tip", base)
	}
	sent := 0
	n := dev.Drain(base, func(api.Item) { sent++ })
	waitIdle(mainLoop)
	fmt.Println("notify queued:", dev.Notify.Len(), "drained:", n, "ui callbacks:", sent)

	// 高频定位：连续有效点在主线程队列里同 key 合并，只回调最新一帧。
	emitted := make(chan api.Fix, 4)
	_ = dev.Feed(api.Fix{Lat: 31.2, Lon: 121.5, AccuracyM: 10, AtMS: 1000}, func(f api.Fix) { emitted <- f })
	_ = dev.Feed(api.Fix{Lat: 31.21, Lon: 121.5, AccuracyM: 10, AtMS: 2500}, func(f api.Fix) { emitted <- f })
	fmt.Println("loc queue while coalescing:", mainLoop.QueueLen(), "dropped:", mainLoop.Dropped())
	waitIdle(mainLoop)
	close(emitted)
	got := 0
	var last api.Fix
	for f := range emitted {
		got++
		last = f
	}
	fmt.Println("loc ui callbacks:", got, "last lat:", last.Lat)

	if l, err := dev.OpenLink("app://shop/item/42?from=push", func(l *api.Link) {
		fmt.Println("navigate on main:", l.Host+l.Path, "fallback:", l.Fallback)
	}); err != nil {
		fmt.Println("deeplink failed:", err)
	} else {
		waitIdle(mainLoop)
		_ = l
	}
}

// waitIdle 等主线程队列排空；demo 用，生产侧由 Looper 自行驱动。
func waitIdle(l *thread.Loop) {
	deadline := time.Now().Add(time.Second)
	for l.QueueLen() > 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
}
