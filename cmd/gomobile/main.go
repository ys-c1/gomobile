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

	runDeeplinkPolicy()
}

// deeplinkEntries 复刻升级后同名 scheme 被第三方抢注时的入口清单：
// 10 个入口、6 个域名，初始只有 shop/help 两个域名部署了通用链接校验文件。
var deeplinkEntries = []string{
	"app://shop.example.com/item/42?from=push",
	"app://shop.example.com/cart?utm=c1",
	"app://shop.example.com/item/43",
	"app://help.example.com/faq",
	"app://help.example.com/contact",
	"app://order.example.com/order/1001",
	"app://order.example.com/order/1002",
	"app://pay.example.com/callback",
	"app://m.example.com/home",
	"app://promo.example.com/summer",
}

// runDeeplinkPolicy 演示按域名校验状态把入口分成两类，
// 并按 70% 覆盖率阈值在“补校验文件”与“维护降级分支”之间决策。
func runDeeplinkPolicy() {
	fmt.Println("--- deeplink 通用链接覆盖治理 ---")
	cov := deeplink.NewCoverage("shop.example.com", "help.example.com")

	plan1, err := deeplink.BuildPlanFromRaw(deeplinkEntries, cov)
	if err != nil {
		fmt.Fprintln(os.Stderr, "deeplink plan failed:", err)
		return
	}
	fmt.Println("阶段一（现状）:", plan1.Message)
	for _, d := range plan1.Decisions {
		verdict := "通用链接直达，无抢注风险"
		if d.Degradable {
			verdict = "退回自定义 scheme 降级分支，有抢注风险"
		}
		fmt.Printf("  %s | %s | %s\n", d.Domain, d.Class, verdict)
	}
	fmt.Printf("  校验文件补建清单（%d 个域名，成本随域名数线性）: %v\n",
		len(plan1.PendingDomains), plan1.PendingDomains)
	if len(plan1.PendingFiles) > 0 {
		fmt.Println("  示例校验文件地址:", plan1.PendingFiles[0].URL)
	}

	// 阶段二：优先给覆盖入口最多的未校验域名 order.example.com 补校验文件，
	// 覆盖率 50% -> 70%，恰好越过阈值边界。
	cov.Add("order.example.com")
	plan2, err := deeplink.BuildPlanFromRaw(deeplinkEntries, cov)
	if err != nil {
		fmt.Fprintln(os.Stderr, "deeplink plan failed:", err)
		return
	}
	fmt.Println("阶段二（补 order 校验后）:", plan2.Message)
	for _, d := range plan2.Degradable {
		fmt.Printf("  降级分支保留: %s\n", d.SchemeURL)
	}

	// 阶段三：补齐其余域名的校验文件，可降级集合归零。
	for _, d := range plan2.PendingDomains {
		cov.Add(d)
	}
	plan3, err := deeplink.BuildPlanFromRaw(deeplinkEntries, cov)
	if err != nil {
		fmt.Fprintln(os.Stderr, "deeplink plan failed:", err)
		return
	}
	fmt.Println("阶段三（全部域名校验后）:", plan3.Message)
}
