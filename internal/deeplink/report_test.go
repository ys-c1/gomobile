package deeplink

import (
	"math/rand"
	"strings"
	"testing"
	"time"
)

func TestRenderReportHTML(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	obs := Profile{MinCut: SystemMinCut, MaxCut: SystemMaxCut, Devices: 200}.
		Measure(rng, []int{1024, 2048, 3072, 4096, 8192})
	html, err := RenderReportHTML(ReportData{
		GeneratedAt:  time.Date(2026, 12, 6, 3, 0, 0, 0, time.UTC),
		Profile:      Profile{Devices: 200, MinCut: SystemMinCut, MaxCut: SystemMaxCut},
		Observations: obs,
		ReliableLen:  ReliableLen,
		MinCut:       SystemMinCut,
		MaxCut:       SystemMaxCut,
		MaxPayload:   ShortlinkMaxPayload,
		ExternalLo:   ReliableLen + 1,
		ExternalHi:   ShortlinkMaxPayload,
		DefaultTTL:   72 * time.Hour,
		MaxTTL:       30 * 24 * time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<!doctype html>",
		"深链参数截断标定报告",
		"application/json",
		"2,049",  // 千分位下界
		"16,384", // 千分位上界
		"3 天",    // 默认 TTL：72 小时按天显示
		"30 天",   // TTL 上限
		"系统截断成立",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("报告缺少 %q", want)
		}
	}
	if strings.Contains(html, "</script>{") {
		t.Fatal("内嵌 JSON 不应在脚本外泄漏")
	}

	// 不足一天的 TTL 按小时显示。
	hourly, err := RenderReportHTML(ReportData{
		GeneratedAt: time.Date(2026, 12, 6, 3, 0, 0, 0, time.UTC),
		Profile:     Profile{Devices: 1, MinCut: SystemMinCut, MaxCut: SystemMaxCut},
		ReliableLen: ReliableLen, MinCut: SystemMinCut, MaxCut: SystemMaxCut,
		MaxPayload: ShortlinkMaxPayload, ExternalLo: ReliableLen + 1, ExternalHi: ShortlinkMaxPayload,
		DefaultTTL: 36 * time.Hour, MaxTTL: 30 * 24 * time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(hourly, "36 小时") {
		t.Fatal("不足一天的 TTL 应按小时显示")
	}
}
