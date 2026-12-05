package main

import (
	"context"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gomobile/api"
	"gomobile/internal/deeplink"
	"gomobile/internal/model"
	"gomobile/internal/shortlink"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "demo":
		err = runDemo()
	case "measure":
		err = runMeasure(os.Args[2:])
	case "externalize":
		err = runExternalize(os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "failed:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: gomobile <demo|measure|externalize> [flags]")
}

func runDemo() error {
	dev, err := api.New(api.DefaultOptions())
	if err != nil {
		return err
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
	return nil
}

// measureLengths 覆盖可靠长度下方、截断分布带内（含中点）与饱和带外。
var measureLengths = []int{512, 1024, 1536, 2048, 2304, 2560, 2816, 3072, 3328, 3584, 3840, 4096, 5120, 8192}

func runMeasure(args []string) error {
	fs := flag.NewFlagSet("measure", flag.ContinueOnError)
	devices := fs.Int("devices", 4000, "参与标定的模拟设备数")
	outDir := fs.String("out", "artifacts", "报告与数据输出目录")
	if err := fs.Parse(args); err != nil {
		return err
	}

	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	profile := deeplink.Profile{
		MinCut:  deeplink.SystemMinCut,
		MaxCut:  deeplink.SystemMaxCut,
		Devices: *devices,
	}
	obs := profile.Measure(rng, measureLengths)

	fmt.Printf("截断点分布带：%d–%d 字节，模拟设备 %d 台\n\n", profile.MinCut, profile.MaxCut, profile.Devices)
	fmt.Printf("%10s %12s %12s %10s\n", "长度(字节)", "理论概率", "实测概率", "偏差(pp)")
	for _, o := range obs {
		fmt.Printf("%10d %11.1f%% %11.1f%% %+9.1f\n",
			o.Length, o.Theory*100, o.Empirical*100, (o.Empirical-o.Theory)*100)
	}
	fmt.Println()
	fmt.Printf("外置区间反解：下界=可靠长度 %d B，上界=短链容量 %d B\n",
		deeplink.ReliableLen, deeplink.ShortlinkMaxPayload)
	fmt.Printf("体量 <= %d 内联；%d–%d 外置短链；> %d 拒绝\n\n",
		deeplink.ReliableLen, deeplink.ReliableLen+1, deeplink.ShortlinkMaxPayload, deeplink.ShortlinkMaxPayload)

	rep := deeplink.ReportData{
		GeneratedAt:  time.Now(),
		Profile:      profile,
		Observations: obs,
		ReliableLen:  deeplink.ReliableLen,
		MinCut:       deeplink.SystemMinCut,
		MaxCut:       deeplink.SystemMaxCut,
		MaxPayload:   deeplink.ShortlinkMaxPayload,
		ExternalLo:   deeplink.ReliableLen + 1,
		ExternalHi:   deeplink.ShortlinkMaxPayload,
		DefaultTTL:   shortlink.DefaultTTL,
		MaxTTL:       shortlink.MaxTTL,
	}
	html, err := deeplink.RenderReportHTML(rep)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		return err
	}
	htmlPath := filepath.Join(*outDir, "deeplink-truncation-report.html")
	if err := os.WriteFile(htmlPath, []byte(html), 0o644); err != nil {
		return err
	}
	csvPath := filepath.Join(*outDir, "deeplink-truncation.csv")
	if err := os.WriteFile(csvPath, []byte(renderCSV(obs)), 0o644); err != nil {
		return err
	}
	fmt.Println("报告已写出：", htmlPath)
	fmt.Println("数据已写出：", csvPath)
	return nil
}

func renderCSV(obs []deeplink.Observation) string {
	var b strings.Builder
	b.WriteString("length_bytes,theory_probability,empirical_probability\n")
	for _, o := range obs {
		fmt.Fprintf(&b, "%d,%.4f,%.4f\n", o.Length, o.Theory, o.Empirical)
	}
	return b.String()
}

func runExternalize(args []string) error {
	fs := flag.NewFlagSet("externalize", flag.ContinueOnError)
	payloadKB := fs.Int("kb", 4, "待外置参数体量（KiB），超过短链容量会被拒绝")
	ttlMin := fs.Int("ttl-min", int(shortlink.DefaultTTL/time.Minute), "短链有效期分钟数")
	if err := fs.Parse(args); err != nil {
		return err
	}

	target := "app://shop/item/42?payload=" + strings.Repeat("x", *payloadKB*1024)
	switch deeplink.Plan(len(target)) {
	case deeplink.DecisionInline:
		fmt.Printf("参数 %d B 在可靠长度 %d B 内，直接内联，无需短链\n", len(target), deeplink.ReliableLen)
		return nil
	case deeplink.DecisionReject:
		fmt.Printf("参数 %d B 超过短链容量 %d B，拒绝生成\n", len(target), deeplink.ShortlinkMaxPayload)
		return model.ErrBadOption
	}

	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	cur := now
	svc, err := shortlink.New(shortlink.NewMemStore(), "https://s.ex.co/", deeplink.ShortlinkMaxPayload,
		shortlink.WithClock(func() time.Time { return cur }))
	if err != nil {
		return err
	}

	ttl := time.Duration(*ttlMin) * time.Minute
	link, err := svc.Shorten(context.Background(), target, ttl)
	if err != nil {
		return err
	}
	fmt.Printf("参数体量 %d B 落在外置区间，置换短链（短链本身仅 %d B）\n", len(target), len(link))
	fmt.Println("短链：", link)

	e, err := svc.Resolve(context.Background(), link)
	fmt.Printf("有效期内解析：target 长度 %d，过期时刻 %s，err=%v\n", len(e.Target), e.Expires.Format(time.RFC3339), err)

	cur = now.Add(ttl + time.Second)
	if _, err := svc.Resolve(context.Background(), link); err != nil {
		fmt.Printf("跨过过期时刻后解析：%v（旧链接不可再还原）\n", err)
	} else {
		fmt.Println("异常：过期链接仍可解析")
	}
	return nil
}
