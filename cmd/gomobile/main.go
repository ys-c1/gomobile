package main

import (
	"fmt"
	"os"
	"time"

	"gomobile/api"
	"gomobile/internal/deeplink"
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

	// 能力协商：未挂探针时新方法默认判不支持，直接走本地降级而不是盲调老原生。
	link := "app://shop/item?id=42"
	rep2, err2 := dev.CallGuarded("deeplink.parse", link, nil, func(method, payload string) (model.Reply, error) {
		l, perr := deeplink.Parse(payload)
		if perr != nil {
			return model.Reply{}, perr
		}
		return model.Reply{Payload: "fallback -> " + l.Fallback}, nil
	})
	fmt.Println("guarded deeplink:", rep2.Payload, "err:", err2)

	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 6; i++ {
		_ = dev.Schedule("tip", base)
	}
	fmt.Println("notify queued:", dev.Notify.Len(), "sent:", dev.Notify.Drain(base))

	ok1, why1 := dev.Feed(api.Fix{Lat: 31.2, Lon: 121.5, AccuracyM: 10, AtMS: 1000})
	ok2, why2 := dev.Feed(api.Fix{Lat: 31.20001, Lon: 121.5, AccuracyM: 10, AtMS: 1500})
	fmt.Println("fix1:", ok1, why1, "fix2:", ok2, why2)
}
