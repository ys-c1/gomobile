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
		fmt.Fprintln(os.Stderr, "usage: gomobile demo|deeplink")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "demo":
		runDemo()
	case "deeplink":
		runDeeplinkTable()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q (want demo|deeplink)\n", os.Args[1])
		os.Exit(2)
	}
}

func runDemo() {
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

	// 深链热启动回归：第二条推送必须覆盖第一条意图。
	r1, _ := dev.Launch("app://shop/item/42?from=push", base)
	fmt.Println("push1 (cold):", r1.Intent.Target(), "warm=", r1.Warm)
	r2, _ := dev.Launch("app://shop/item/43?from=push", base.Add(time.Minute))
	fmt.Println("push2 (warm):", r2.Intent.Target(), "warm=", r2.Warm, "evicted=", r2.Evicted)
}

// legacyFirstWriter 复现修复前“首次写入、后续复用”的热启动语义。
type legacyFirstWriter struct {
	first *deeplink.Link
}

func (w *legacyFirstWriter) accept(raw string) string {
	l, err := deeplink.Parse(raw)
	if err != nil {
		return "parse-error"
	}
	if w.first == nil {
		w.first = l
	}
	return w.first.TargetKey()
}

// runDeeplinkTable 用 10 条“第二条推送”序列复现冷热路径打开结果。
// 样本构成对齐现场实测：6 次换品、4 次重复同品。
func runDeeplinkTable() {
	pairs := [][2]string{
		{"42", "43"}, {"42", "42"}, {"43", "44"}, {"44", "44"}, {"42", "45"},
		{"45", "43"}, {"43", "43"}, {"42", "44"}, {"44", "42"}, {"45", "45"},
	}
	base := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)

	fmt.Println("| 用例 | 期望(第二条) | 冷启动打开 | 冷错 | 热启动·旧逻辑 | 旧错 | 热启动·修复 | 修复错 |")
	fmt.Println("|---|---|---|---|---|---|---|---|")

	coldErr, legacyErr, fixedErr := 0, 0, 0
	for i, p := range pairs {
		push1 := "app://shop/item/" + p[0] + "?from=push"
		push2 := "app://shop/item/" + p[1] + "?from=push"
		wantLink, _ := deeplink.Parse(push2)
		want := wantLink.TargetKey()

		cold := deeplink.NewLauncher(deeplink.DefaultFlowPolicy())
		cr, _ := cold.Accept(push2, base)
		coldOpen := cr.Intent.Target()
		coldBad := coldOpen != want
		if coldBad {
			coldErr++
		}

		legacy := &legacyFirstWriter{}
		legacy.accept(push1)
		warmLegacy := legacy.accept(push2)
		legacyBad := warmLegacy != want
		if legacyBad {
			legacyErr++
		}

		fixed := deeplink.NewLauncher(deeplink.DefaultFlowPolicy())
		_, _ = fixed.Accept(push1, base)
		fr, _ := fixed.Accept(push2, base.Add(time.Minute))
		warmFixed := fr.Intent.Target()
		fixedBad := warmFixed != want
		if fixedBad {
			fixedErr++
		}

		mark := func(bad bool) string {
			if bad {
				return "❌"
			}
			return "✅"
		}
		fmt.Printf("| case%02d | %s | %s | %s | %s | %s | %s | %s |\n",
			i+1, want, coldOpen, mark(coldBad), warmLegacy, mark(legacyBad), warmFixed, mark(fixedBad))
	}

	n := len(pairs)
	fmt.Printf("\n汇总：冷启动错误 %d/%d（%.0f%%）；热启动旧逻辑错误 %d/%d（%.0f%%）；热启动修复后错误 %d/%d（%.0f%%）\n",
		coldErr, n, float64(coldErr)/float64(n)*100,
		legacyErr, n, float64(legacyErr)/float64(n)*100,
		fixedErr, n, float64(fixedErr)/float64(n)*100)
}
