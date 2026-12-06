// Command sensorbench 跑传感器频率治理的全套核对与两版对比，
// 并把 JSON / Markdown 报告 / 自包含 HTML 图表写到 artifacts/ 目录。
//
//	go run ./cmd/sensorbench [out-dir]
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"gomobile/internal/sensor"
)

func main() {
	outDir := "artifacts"
	if len(os.Args) > 1 {
		outDir = os.Args[1]
	}
	a := sensor.BuildAnalysis(time.Now().UTC())
	if err := sensor.WriteArtifacts(outDir, a); err != nil {
		fmt.Fprintln(os.Stderr, "write artifacts failed:", err)
		os.Exit(1)
	}

	iv := a.Interval
	fmt.Println("== 传感器采样频率治理核对 ==")
	fmt.Printf("轨迹种子 %d，事件 %d 个；基准画像 %s [%.0f–%.0f Hz]\n",
		a.Seed, len(a.Trace.Events), a.Profile.Name, a.Profile.MinHz, a.Profile.MaxHz)
	fmt.Printf("可用区间(95%%门槛): 下端 %gHz 完整率 %.1f%%；上端 %gHz 完整率 %.1f%%；插值交点 %.1fHz\n",
		iv.LowHz, iv.LowRow.Completeness*100, iv.HighHz, iv.HighRow.Completeness*100, iv.CrossHzInterpol)
	fmt.Printf("区间两端耗电: %.2f%%/h -> %.2f%%/h (差 %.2fpp, %.2fx)\n",
		iv.Band.Low.DrainPctPerHour, iv.Band.High.DrainPctPerHour,
		iv.Band.DrainDeltaPct, iv.Band.EnergyRatio)
	fmt.Printf("全范围两端: %gHz %.2f%%/h -> %gHz %.2f%%/h (%.2fx)\n",
		iv.OuterMinHz, iv.OuterMinRow.DrainPctPerHour,
		iv.OuterMaxHz, iv.OuterMaxRow.DrainPctPerHour, iv.Outer.EnergyRatio)

	p, l := a.Page, a.Low
	fmt.Printf("\n[页面停留 1h · 100%%起步] 固定: 掉电 %.2f%% (结束 %.2f%%) | 自适应: 掉电 %.2f%% (结束 %.2f%%, 切换 %d 次)\n",
		p.Fixed.DrainPct, p.Fixed.EndBatteryPct, p.Adaptive.DrainPct, p.Adaptive.EndBatteryPct, p.Adaptive.SwitchCount)
	fmt.Printf("耗电倍数 = %.3f× (能耗 %.0f vs %.0f mJ, 省 %.0f mJ)\n",
		p.DrainRatio, p.Fixed.EnergyMJ, p.Adaptive.EnergyMJ, p.SavedEnergyMJ)
	fmt.Printf("\n[低电量 15%%起步] 固定耗尽于 %ds；自适应 %s；结束余电 %.2f%%\n",
		l.Fixed.EmptyAtSec, enduranceShort(a.Endurance), l.Adaptive.EndBatteryPct)
	fmt.Printf("防抖压力: 2s 交替 120s 内原始变化 %d 次 -> 实际切换 %d 次；10s 切换 %d 次 -> 落地 %d 次\n",
		a.FlapFast.RawTargetChanges, a.FlapFast.AppliedSwitches,
		a.FlapSlow.RawTargetChanges, a.FlapSlow.AppliedSwitches)

	abs, _ := filepath.Abs(outDir)
	fmt.Printf("\n产物已写入 %s:\n  sensor-frequency.json\n  sensor-frequency-report.md\n  sensor-frequency.html\n", abs)
}

func enduranceShort(e sensor.EnduranceResult) string {
	if e.AdaptiveEmptyAtSec > 0 {
		return fmt.Sprintf("第 %ds 耗尽", e.AdaptiveEmptyAtSec)
	}
	return fmt.Sprintf("%dh 未耗尽(余电 %.2f%%)", e.HorizonSec/3600, e.AdaptiveEndPct)
}
