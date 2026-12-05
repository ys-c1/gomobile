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

	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 6; i++ {
		_ = dev.Schedule("tip", base)
	}
	fmt.Println("notify queued:", dev.Notify.Len(), "sent:", dev.Notify.Drain(base))

	ok1, why1 := dev.Feed(api.Fix{Lat: 31.2, Lon: 121.5, AccuracyM: 10, AtMS: 1000})
	ok2, why2 := dev.Feed(api.Fix{Lat: 31.20001, Lon: 121.5, AccuracyM: 10, AtMS: 1500})
	fmt.Println("fix1:", ok1, why1, "fix2:", ok2, why2)

	// 深链三层回退链：应用直达 -> 网页同路径承接 -> 商店安装兜底。
	// 回退地址保留目标路径，绝不写成首页。
	link, err := deeplink.Parse("app://shop/item/42?from=push")
	if err != nil {
		fmt.Fprintln(os.Stderr, "deeplink parse failed:", err)
		os.Exit(1)
	}
	builder, err := deeplink.NewChainBuilder(deeplink.ChainConfig{
		WebOrigin: "https://shop.example.com",
		Routes: map[string]string{
			"/item/42":  "",
			"/help/faq": "/help/faq",
		},
		StoreURL: "https://apps.apple.com/cn/app/id123456789",
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "deeplink builder failed:", err)
		os.Exit(1)
	}
	chain := builder.Build(link)
	fmt.Printf("deeplink: %s fallback=%s carriers=%d %v consistency=%.2f\n",
		link.Raw, link.Fallback, chain.Len(), chain.Carriers(),
		builder.RouteTable().ConsistencyRate([]string{"/item/42", "/help/faq", "/order/9"}))
	for _, hop := range chain.Hops {
		fmt.Printf("  #%d %s(%s) samePath=%v -> %s\n",
			hop.Priority, hop.Carrier, hop.Carrier.Label(), hop.SamePath, hop.URL)
	}
}
