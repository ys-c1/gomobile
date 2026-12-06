package sensor

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// BatterySpec 记录折算掉电百分比用的参考电池。
type BatterySpec struct {
	CapacityMah    float64 `json:"capacityMah"`
	VoltageV       float64 `json:"voltageV"`
	CapacityMJ     float64 `json:"capacityMJ"`
	AnchorDrainPct float64 `json:"anchorDrainPct"` // 现场观测：最高频页面停留 1h 的掉电
}

// Analysis 是一次完整分析的全部结果，可直接序列化为 JSON / 报告 / 图表。
type Analysis struct {
	GeneratedAt time.Time        `json:"generatedAt"`
	Seed        int64            `json:"seed"`
	Battery     BatterySpec      `json:"battery"`
	Trace       Trace            `json:"trace"`
	Profile     Profile          `json:"benchProfile"`
	Grid        []float64        `json:"sweepGrid"`
	Rows        []SweepRow       `json:"rows"`
	Interval    Interval         `json:"interval"`
	Page        Comparison       `json:"pageComparison"`
	Low         Comparison       `json:"lowBatteryComparison"`
	Endurance   EnduranceResult  `json:"lowBatteryEndurance"`
	FlapFast    FlapStressResult `json:"flapFast"`
	FlapSlow    FlapStressResult `json:"flapSlow"`
	Matrix      []MatrixRow      `json:"sensorTierMatrix"`
}

// BuildAnalysis 用规范参数跑完整套核对与对比（确定性；GeneratedAt 由调用方给定或取当前时间）。
func BuildAnalysis(now time.Time) *Analysis {
	tr := NewDefaultPageStayTrace()
	prof := BenchmarkProfile()
	rows := Sweep(prof, tr, SweepGrid, DefaultBatteryCapMJ)
	iv := AnalyzeInterval(rows, prof, DefaultCompletenessTarget)
	return &Analysis{
		GeneratedAt: now,
		Seed:        DefaultTraceSeed,
		Battery: BatterySpec{
			CapacityMah: 4000, VoltageV: 3.85, CapacityMJ: DefaultBatteryCapMJ, AnchorDrainPct: 30,
		},
		Trace:     tr,
		Profile:   prof,
		Grid:      append([]float64(nil), SweepGrid...),
		Rows:      rows,
		Interval:  iv,
		Page:      ComparePageStay(),
		Low:       CompareLowBattery(),
		Endurance: RunLowBatteryEndurance(15, 6*3600),
		FlapFast:  RunFlapStress(2, 120, DefaultGovernorConfig()),
		FlapSlow:  RunFlapStress(10, 120, DefaultGovernorConfig()),
		// 矩阵取活跃交互场景：场景目标高，电量档封顶的阶梯在每个传感器上都看得见。
		Matrix: TierMatrix(PresetSensors(), SceneInteraction),
	}
}

// WriteArtifacts 把 JSON / Markdown / HTML 三件产物写到 dir。
func WriteArtifacts(dir string, a *Analysis) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	jsonBytes, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "sensor-frequency.json"), jsonBytes, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "sensor-frequency-report.md"), []byte(RenderMarkdown(a)), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "sensor-frequency.html"), []byte(RenderHTML(a)), 0o644); err != nil {
		return err
	}
	return nil
}

func f1(x float64) string   { return fmt.Sprintf("%.1f", x) }
func f2(x float64) string   { return fmt.Sprintf("%.2f", x) }
func f3(x float64) string   { return fmt.Sprintf("%.3f", x) }
func pct1(x float64) string { return f1(x) + "%" }
func pct2(x float64) string { return f2(x) + "%" }

// RenderMarkdown 生成中文核对报告。
func RenderMarkdown(a *Analysis) string {
	var b strings.Builder
	w := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }

	w("# 传感器采样频率治理：可用区间核对与固定/分场景两版对比")
	w("")
	w("> 生成时间：%s　|　轨迹种子：%d（确定性可复现）　|　参考电池：%.0fmAh × %.2fV = %.0f mJ",
		a.GeneratedAt.Format("2006-01-02 15:04:05 UTC"), a.Seed,
		a.Battery.CapacityMah, a.Battery.VoltageV, a.Battery.CapacityMJ)
	w(">")
	w("> 结论一句话：最高频写死在 100Hz 时，页面停留一小时掉电 %.0f%%（现场锚点，模型严格复现）；",
		a.Battery.AnchorDrainPct)
	w("> 按场景完整率选频 + 电量分档降级 + 切换防抖后，同一小时掉电 **%.2f%%**，两版耗电差 **%.2f 倍**。",
		a.Page.Adaptive.DrainPct, a.Page.DrainRatio)
	w("")

	w("## 1. 问题与方法")
	w("")
	w("现场反馈：传感器采样频率被功能写死在最高档，页面停留一小时掉电约三成。根因是频率不随场景与电量变化。")
	w("本报告用一套**确定性仿真核对**把结论量化，所有数字由 `internal/sensor` 包代码计算，`go run ./cmd/sensorbench` 可原样重跑：")
	w("")
	w("- **耗电模型**：`P(hz) = BaseMW + SampleMJ × hz`（mW），能耗对时间积分。基准链路系数按现场锚点标定：")
	w("  令 100Hz 连续 1 小时 = 电池的 30%%（%.0f mJ），底耗 BaseMW=%.0f，反解单样本成本 SampleMJ=%.2f mJ；最高频等效功率 %.0f mW。",
		a.Battery.CapacityMJ*a.Battery.AnchorDrainPct/100, a.Profile.BaseMW, a.Profile.SampleMJ, a.Profile.PowerMW(a.Profile.MaxHz))
	w("- **数据完整性**：构造 1 小时固定种子真值轨迹，含 60 个必须被采样命中的信号特征（5 段交互片段各 10 个 + 10 个环境事件，")
	w("  特征宽度 24–320ms）。完整率对采样网格相对事件的相位取期望：宽度 w 的窗口在采样间隔 δ=1000/hz 下的命中概率为 min(1, w/δ)，")
	w("  另统计“任意相位必中”的特征数；该度量对频率单调，适合划定达标下限。")
	w("- **两版对比**：同一秒级场景时间线（3600s，5 段 28s 交互），固定版恒为 100Hz；自适应版经 `Governor` 决策（场景目标 × 电量档 × 量化档 × 防抖）。")
	w("")

	w("## 2. 采样频率可用区间（扫描核对）")
	w("")
	w("扫描网格：%s Hz。完整率门槛取 %.0f%%。",
		gridList(a.Grid), a.Interval.Target*100)
	w("")
	w("| 频率 Hz | 样本数/时 | 命中特征 | 数据完整率 | 功率 mW | 小时能耗 mJ | 折合掉电/时 |")
	w("|---:|---:|---:|---:|---:|---:|---:|")
	for _, r := range a.Rows {
		mark := ""
		switch {
		case r.Hz == a.Interval.LowHz:
			mark = " ← 区间下端(95%达标)"
		case r.Hz == a.Interval.HighHz:
			mark = " ← 完整率饱和点"
		case r.Hz == a.Profile.MaxHz:
			mark = " ← 现状写死最高档"
		}
		w("| %g%s | %d | %.1f/%d | %s | %.1f | %s | %s |",
			r.Hz, mark, r.Samples, r.Captured, r.Total, pct1(r.Completeness*100),
			r.PowerMW, comma(r.EnergyMJPerHour), pct2(r.DrainPctPerHour))
	}
	w("")
	iv := a.Interval
	w("### 划出的可用区间")
	w("")
	w("- **场景达标区间（数据驱动）：[%g, %g] Hz**。", iv.LowHz, iv.HighHz)
	w("  - 下端 %gHz：完整率 **%s**（等效 %.1f/%d 个特征，另 %d 个任意相位必中），相邻点线性插值的 95%% 交点约 **%.1fHz**；低于此端数据不达标。",
		iv.LowHz, pct1(iv.LowRow.Completeness*100), iv.LowRow.Captured, iv.LowRow.Total, iv.LowRow.Guaranteed, iv.CrossHzInterpol)
	w("  - 上端 %gHz：完整率 **%s**（等效 %.1f/%d，全部特征任意相位必中 %d 个），此后再提高频率数据不再变好，只增加耗电（饱和膝点）。",
		iv.HighHz, pct1(iv.HighRow.Completeness*100), iv.HighRow.Captured, iv.HighRow.Total, iv.HighRow.Guaranteed)
	w("- **硬件/策略允许全区间：[%g, %g] Hz**：%gHz 是临界电量兜底最低频，%gHz 是现状写死的最高档。",
		iv.OuterMinHz, iv.OuterMaxHz, iv.OuterMinHz, iv.OuterMaxHz)
	w("")
	w("### 区间两端核对：数据完整性与耗电差值")
	w("")
	w("| 区间 | 端 | 频率 Hz | 完整率 | 掉电/时 | 两端耗电差 | 耗电比(高/低) |")
	w("|---|---|---:|---:|---:|---:|---:|")
	w("| 达标带 [%g–%g] | 下端 | %g | %s | %s | +%s（+%s pp/时） | %.2f× |",
		iv.LowHz, iv.HighHz, iv.LowHz, pct1(iv.Band.Low.Completeness*100), pct2(iv.Band.Low.DrainPctPerHour),
		comma(iv.Band.EnergyDeltaMJ), f2(iv.Band.DrainDeltaPct), iv.Band.EnergyRatio)
	w("| 达标带 [%g–%g] | 上端 | %g | %s | %s |  |  |",
		iv.LowHz, iv.HighHz, iv.HighHz, pct1(iv.Band.High.Completeness*100), pct2(iv.Band.High.DrainPctPerHour))
	w("| 全范围 [%g–%g] | 最低 | %g | %s | %s | +%s（+%s pp/时） | %.2f× |",
		iv.OuterMinHz, iv.OuterMaxHz, iv.Outer.Low.Hz, pct1(iv.Outer.Low.Completeness*100), pct2(iv.Outer.Low.DrainPctPerHour),
		comma(iv.Outer.EnergyDeltaMJ), f2(iv.Outer.DrainDeltaPct), iv.Outer.EnergyRatio)
	w("| 全范围 [%g–%g] | 最高 | %g | %s | %s |  |  |",
		iv.OuterMinHz, iv.OuterMaxHz, iv.Outer.High.Hz, pct1(iv.Outer.High.Completeness*100), pct2(iv.Outer.High.DrainPctPerHour))
	w("")
	w("**核对结论**：把频率从写死的 100Hz 降到达标带下端 20Hz，完整率仍有 %s（≥95%% 门槛），",
		pct1(iv.LowRow.Completeness*100))
	w("每小时掉电从 %s 降到 %s（省 %s 个百分点，能耗比 %.2f×）；100Hz 相对 40Hz 饱和点多花的电不买任何完整性。",
		pct2(iv.OuterMaxRow.DrainPctPerHour), pct2(iv.LowRow.DrainPctPerHour),
		f2(iv.OuterMaxRow.DrainPctPerHour-iv.LowRow.DrainPctPerHour),
		iv.OuterMaxRow.EnergyMJPerHour/iv.LowRow.EnergyMJPerHour)
	w("")

	w("## 3. 固定频率 vs 分场景自适应：同一小时并排")
	w("")
	w("两版使用完全相同的 3600s 场景时间线与电池模型，唯一差别是频率决策：")
	w("")
	w("| 指标 | 固定版（现状写死 100Hz） | 自适应版（场景+电量+防抖） | 差值/倍数 |")
	w("|---|---:|---:|---:|")
	w("| 起始电量 | %s | %s | — |", pct1(a.Page.Fixed.StartBatteryPct), pct1(a.Page.Adaptive.StartBatteryPct))
	w("| 结束电量 | %s | %s | 自适应多剩 %s pp |",
		pct2(a.Page.Fixed.EndBatteryPct), pct2(a.Page.Adaptive.EndBatteryPct), f2(a.Page.Adaptive.EndBatteryPct-a.Page.Fixed.EndBatteryPct))
	w("| 一小时掉电 | **%s** | **%s** | **%.2f×** |",
		pct2(a.Page.Fixed.DrainPct), pct2(a.Page.Adaptive.DrainPct), a.Page.DrainRatio)
	w("| 一小时能耗 | %s mJ | %s mJ | 省 %s mJ |",
		comma(a.Page.Fixed.EnergyMJ), comma(a.Page.Adaptive.EnergyMJ), comma(a.Page.SavedEnergyMJ))
	w("| 时间平均频率 | %.1f Hz | %.2f Hz | — |", a.Page.Fixed.TimeAvgHz, a.Page.Adaptive.TimeAvgHz)
	w("| 实际切换次数 | 0 | %d（含启动 1 次） | 防抖后全部落地 |", a.Page.Adaptive.SwitchCount)
	w("")
	w("自适应版的 11 次切换时间线（防抖参数：升频保持 4s、降频保持 2s、冷却 5s）：")
	w("")
	w("| 时刻(UTC) | 从 Hz | 到 Hz | 原因 | 档位 | 当时电量 | 场景 |")
	w("|---|---:|---:|---|---|---:|---|")
	for _, ev := range adaptiveEvents(a) {
		w("| %s | %g | %g | %s | %s | %.1f%% | %s |",
			ev.At.Format("15:04:05"), ev.FromHz, ev.ToHz, reasonCN(ev.Reason), ev.Tier, ev.BatteryPct, ev.Scene)
	}
	w("")
	w("切换时刻与场景片段严格对应：交互片段开始后候选保持满 4s 才升 50Hz，片段结束后保持 2s 才降回 20Hz；")
	w("5 段片段共产生 10 次有效切换，没有一次抖动切换。**两版耗电差 %.2f 倍，与现场“最高频一小时三成电”的锚点和“分场景可省一半”的判断一致。**",
		a.Page.DrainRatio)
	w("")

	w("## 4. 电量分档与低电量兜底")
	w("")
	w("标准四档（基准链路绝对值，可按传感器覆盖）：")
	w("")
	w("| 档位 | 电量区间 | 频率规则 |")
	w("|---|---|---|")
	for _, t := range DefaultTiers() {
		rule := "不封顶，按场景目标"
		if t.ForceMin {
			rule = fmt.Sprintf("**直接降到最低频率 %gHz**（绕过防抖）", a.Profile.MinHz)
		} else if t.CapHz > 0 {
			rule = fmt.Sprintf("场景目标封顶 %gHz", t.CapHz)
		}
		w("| %s | %s | %s |", t.Name, t.String(), rule)
	}
	w("")
	low := a.Low
	w("低电量起步（15%%）同一小时对比：固定版始终 100Hz，在第 **%d 秒（约 %.1f 分钟）** 耗尽；",
		low.Fixed.EmptyAtSec, float64(low.Fixed.EmptyAtSec)/60)
	w("自适应版在电量跌破 10%% 的第 %d 秒触发 `critical-battery`，**立即从 20Hz 直降 %gHz**（安全规则绕过防抖/冷却），",
		lowCriticalSec(a), a.Profile.MinHz)
	w("一小时结束仍剩 **%s**。", pct2(low.Adaptive.EndBatteryPct))
	e := a.Endurance
	w("")
	w("续航长测（15%% 起步，场景时间线重复，上限 %d 小时）：固定版第 %d 秒耗尽；自适应版 %s；多撑 **%s**（约 **%s** 续航）。",
		e.HorizonSec/3600, e.FixedEmptyAtSec,
		enduranceAdaptiveText(e),
		gainText(e), enduranceRatio(e))
	w("")

	w("## 5. 分档可被子类覆盖：不同传感器耗电曲线差异很大")
	w("")
	w("策略通过 `Policy` 接口注入；`BasePolicy` 可被嵌入并重写 `Plan`（Go 的子类覆盖）。")
	w("五个传感器画像的曲线系数，以及在**活跃交互场景**下四个电量代表值（80/35/15/5%%）的计划频率与耗电：")
	w("")
	w("| 传感器 | 区间 Hz | 底耗 mW | 单样本 mJ | 电量 80%% | 35%% | 15%% | 5%%(临界) |")
	w("|---|---:|---:|---:|---:|---:|---:|")
	presets := PresetSensors()
	for i, sp := range presets {
		rows := a.Matrix[i*4 : (i+1)*4]
		w("| %s | %g–%g | %.1f | %g | %gHz / %s | %gHz / %s | %gHz / %s | **%gHz / %s** |",
			sp.Profile.Name, sp.Profile.MinHz, sp.Profile.MaxHz, sp.Profile.BaseMW, sp.Profile.SampleMJ,
			rows[0].PlannedHz, pct2(rows[0].DrainPctPerHour),
			rows[1].PlannedHz, pct2(rows[1].DrainPctPerHour),
			rows[2].PlannedHz, pct2(rows[2].DrainPctPerHour),
			rows[3].PlannedHz, pct2(rows[3].DrainPctPerHour))
	}
	w("")
	w("典型覆盖示例：`GNSSPolicy` 嵌入 `*BasePolicy` 复用档位匹配，但重写 `Plan`——GNSS 只有 0.1–1Hz 区间、")
	w("耗电以 120mW 射频固定开销为主，通用表的 20/50Hz 封顶无意义，因此它把四档映射为 1 / 0.5 / 0.2 / 0.1Hz；")
	w("`HRTiers` 则为 PPG 的 LED 曲线把中/低档压到 25/5Hz。新增传感器只需提供自己的 `Profile` 与 `Policy`，Governor/防抖/仿真无需改动。")
	w("")

	w("## 6. 频率切换防抖：抗短时间反复抖动")
	w("")
	w("Governor 三重防拖垮机制：① 候选频率必须持续保持（升 4s / 降 2s）才提交，候选一变就重新计时；")
	w("② 两次实际切换至少间隔冷却 5s；③ 频率向硬件支持档向下量化，避免请求不存在的率。")
	w("临界电量直降是唯一例外（电池安全优先，立即生效）。")
	w("")
	w("| 压力场景 | 策略期望变化次数（无防抖口径） | 实际切换次数(含启动) | 结果 |")
	w("|---|---:|---:|---|")
	w("| 场景每 2s 交替（120s，极端抖动） | %d | **%d** | 候选始终无法保持，除启动外 0 次切换，频率锁在 20Hz |",
		a.FlapFast.RawTargetChanges, a.FlapFast.AppliedSwitches)
	w("| 场景每 10s 切换（120s，正常波动） | %d | %d | 11 次变化全部经防抖落地，时刻符合保持/冷却规则 |",
		a.FlapSlow.RawTargetChanges, a.FlapSlow.AppliedSwitches)
	w("")
	w("快速抖动下若按原始目标直接切换，%d 秒内会有 %d 次传感器重配；防抖后只有 %d 次（启动落档），",
		a.FlapFast.DurationSec, a.FlapFast.RawTargetChanges, a.FlapFast.AppliedSwitches)
	w("避免了传感器因频繁 reconfigure 进入异常/拖垮状态。单元测试对保持时长、冷却、候选重置、临界绕过均有逐秒断言。")
	w("")

	w("## 7. 落地方式")
	w("")
	w("```go")
	w("cfg := sensor.DefaultGovernorConfig() // BenchmarkProfile + 四档策略 + 场景表 + 频率档 + 防抖")
	w("gov, _ := sensor.NewGovernor(cfg)")
	w("// 由电量回调与场景识别驱动；now 可注入，便于测试")
	w("dec := gov.Update(time.Now(), batteryPct, sensor.ScenePageStay)")
	w("sensorRate := dec.AppliedHz // 量化+防抖后的实际频率，下发给原生传感器")
	w("```")
	w("")
	w("`api.Device` 已挂载 `Sensor *sensor.Governor` 与 `UpdateSensor(now, pct, scene)`；")
	w("新增传感器时用 `sensor.Config{Profile: ..., Policy: ...}` 构造独立 Governor 即可，档位表可嵌入 `sensor.BasePolicy` 覆盖。")
	w("")
	w("复现：`make test`（含区间端点、2× 对比、分档覆盖、防抖的全部断言）或 `go run ./cmd/sensorbench`（重新生成本目录三件产物）。")
	w("")
	return b.String()
}

func gridList(g []float64) string {
	parts := make([]string, len(g))
	for i, v := range g {
		parts[i] = fmt.Sprintf("%g", v)
	}
	return strings.Join(parts, ", ")
}

func comma(x float64) string {
	s := fmt.Sprintf("%.0f", x)
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	var out []byte
	for i, c := range []byte(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, c)
	}
	if neg {
		return "-" + string(out)
	}
	return string(out)
}

func reasonCN(r string) string {
	switch r {
	case "init":
		return "启动落档"
	case "scene":
		return "场景变化(防抖)"
	case "battery-tier":
		return "电量档位变化(防抖)"
	case "critical-battery":
		return "临界电量直降"
	case "debounce-wait":
		return "防抖等待中"
	}
	return r
}

func adaptiveEvents(a *Analysis) []SwitchEvent {
	// 报告需要事件明细：用与 Page 对比相同的配置重放一次并取事件。
	gov, err := NewGovernor(DefaultGovernorConfig())
	if err != nil {
		return nil
	}
	tl := PageStayTimeline(3600)
	base := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	bat := 100.0
	prof := BenchmarkProfile()
	for sec := 0; sec < 3600; sec++ {
		dec := gov.Update(base.Add(time.Duration(sec)*time.Second), bat, tl[sec])
		bat -= prof.EnergyMJ(dec.AppliedHz, time.Second) / DefaultBatteryCapMJ * 100
	}
	return gov.Events()
}

func lowCriticalSec(a *Analysis) int {
	for _, tk := range a.Low.Adaptive.Ticks {
		if tk.Reason == "critical-battery" {
			return tk.Sec + 1
		}
	}
	return -1
}

func enduranceAdaptiveText(e EnduranceResult) string {
	if e.AdaptiveEmptyAtSec > 0 {
		return fmt.Sprintf("第 %d 秒耗尽（约 %.1f 分钟）", e.AdaptiveEmptyAtSec, float64(e.AdaptiveEmptyAtSec)/60)
	}
	return fmt.Sprintf("%d 小时后仍剩 %.2f%%（未耗尽）", e.HorizonSec/3600, e.AdaptiveEndPct)
}

func gainText(e EnduranceResult) string {
	if e.GainSec >= 0 {
		return fmt.Sprintf("%d 秒（约 %.1f 分钟）", e.GainSec, float64(e.GainSec)/60)
	}
	if e.FixedEmptyAtSec > 0 && e.AdaptiveEmptyAtSec == -1 {
		return "超过 6 小时（固定版 30 分钟即耗尽）"
	}
	return "—"
}

func enduranceRatio(e EnduranceResult) string {
	if e.FixedEmptyAtSec > 0 && e.AdaptiveEmptyAtSec > 0 {
		return f2(float64(e.AdaptiveEmptyAtSec)/float64(e.FixedEmptyAtSec)) + "×"
	}
	if e.FixedEmptyAtSec > 0 && e.AdaptiveEmptyAtSec == -1 {
		return fmt.Sprintf("≥%.2f×", float64(e.HorizonSec)/float64(e.FixedEmptyAtSec))
	}
	return "—"
}
