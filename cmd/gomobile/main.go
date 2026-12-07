package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"gomobile/api"
	"gomobile/internal/model"
	"gomobile/internal/readsync"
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

	// 已读跨设备同步演示：手机标记即本机已读 → 补传到服务端 → 平板按游标拉取；
	// 平板上对同一条通知的重复点击被幂等吸收，不产生第二份已读。
	srv := readsync.NewServer()
	phone := readsync.NewManager(readsync.Config{UserID: "u1", DeviceID: readsync.PhoneDevice, Transport: srv})
	tablet := readsync.NewManager(readsync.Config{UserID: "u1", DeviceID: readsync.TabletDevice, Transport: srv})
	first, _ := phone.MarkRead("n-1001", readsync.WithSource(readsync.SourceTap))
	fmt.Println("phone mark read:", first.Changed, first.Reason, "queued:", first.Queued)
	if err := phone.Retry(context.Background()); err != nil {
		fmt.Println("phone sync err:", err)
	}
	if err := tablet.Retry(context.Background()); err != nil {
		fmt.Println("tablet pull err:", err)
	}
	again, _ := tablet.MarkRead("n-1001")
	fmt.Println("tablet read:", tablet.IsRead("n-1001"), "repeat click changed:", again.Changed, again.Reason)
	fmt.Println("tablet status:", tablet.StatusLine())
}
