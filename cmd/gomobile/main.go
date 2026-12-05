package main

import (
	"fmt"
	"os"
	"time"

	"gomobile/api"
	"gomobile/internal/bridge"
	"gomobile/internal/model"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: gomobile demo|bridge")
		os.Exit(2)
	}
	if os.Args[1] == "bridge" {
		bridgeDemo()
		return
	}
	dev, err := api.New(api.DefaultOptions())
	if err != nil {
		fmt.Fprintln(os.Stderr, "init failed:", err)
		os.Exit(1)
	}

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

// bridgeDemo 演示：按到达顺序配对在乱序下错配，按号配对为零错配；
// 再用号段回收窗口的正反两向失效各跑一遍。
func bridgeDemo() {
	issued := []int{0, 1, 2}
	arrived := []int{2, 1, 0}
	byOrder := bridge.PairByOrder(issued, arrived)
	byNum, orphan := bridge.PairByNumber(issued, arrived)
	fmt.Printf("pairing: order mismatches=%d ratio=%.2f | by-number mismatches=%d orphans=%d\n",
		bridge.Mismatches(byOrder), bridge.MismatchRatio(byOrder), bridge.Mismatches(byNum), orphan)

	// 回收过早：窗口为零，旧号立刻重发，迟到回包落到新请求。
	early := bridge.NewSegment(1, 0)
	at := time.Time{}
	id1, s1, _ := early.Begin(at)
	early.Release(id1, s1, at)
	id2, s2, _ := early.Begin(at)
	serial, ok := early.Deliver(id1, at)
	fmt.Printf("window=0: reply %s -> request serial %d (got %v, new serial %d)\n", id1, serial, ok, s2)
	_ = id2

	// 回收过晚：峰值下号段耗尽。
	late := bridge.NewSegment(4, 10*time.Second)
	for i := 0; i < 4; i++ {
		_, _, _ = late.Begin(at)
	}
	_, _, err := late.Begin(at)
	fmt.Printf("window=10s cap=4: 5th begin err=%v\n", err)

	w := api.Window{Capacity: 2048, PeakRate: 200,
		RTMin: 15 * time.Millisecond, RTMax: 65 * time.Millisecond}
	hi, _ := w.Upper()
	pick, ok := w.Clamp()
	fmt.Printf("window interval: [%v, %v] feasible=%v pick=%v ok=%v\n",
		w.Lower(), hi, w.Feasible(), pick, ok)
}
