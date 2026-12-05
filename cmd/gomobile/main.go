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
		fmt.Fprintln(os.Stderr, "usage: gomobile demo")
		os.Exit(2)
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

	// 定位权限：监听运行中的变更，撤销即按依赖偏序降级，授权则逆序恢复。
	dg, err := dev.BindDegradation(api.NewLocationPlan())
	if err != nil {
		fmt.Fprintln(os.Stderr, "bind degradation failed:", err)
		os.Exit(1)
	}
	greenDot := false
	dg.OnStep(func(s api.Step) {
		if s.Feature == "location-core" {
			greenDot = !s.Down // 核心降级即灭绿点，恢复即点亮
		}
		verb := "降级"
		if !s.Down {
			verb = "恢复"
		}
		fmt.Printf("  %s %s\n", verb, s.Feature)
	})

	fmt.Println("grant location, 绿点:", greenDot)
	dev.RequestPermission("location", api.Granted)
	greenDot = true
	fmt.Println("用户在系统设置撤销定位（监听即时触发，不轮询）：")
	dev.RequestPermission("location", api.Denied)
	fmt.Println("撤销后绿点:", greenDot, "核心可用:", dg.Active("location-core"))
	fmt.Println("重新授权：")
	dev.RequestPermission("location", api.Granted)
	fmt.Println("恢复后绿点:", greenDot, "核心可用:", dg.Active("location-core"))
}
