package sensor

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func approx(t *testing.T, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Fatalf("数值不符：got=%v want=%v tol=%v", got, want, tol)
	}
}

// TestBenchmarkAnchor 验证标定模型严格复现现场锚点：100Hz 一小时掉电 30%。
func TestBenchmarkAnchor(t *testing.T) {
	p := BenchmarkProfile()
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	approx(t, p.PowerMW(p.MaxHz), 4620, 1e-6)
	approx(t, p.DrainPctPerHour(p.MaxHz, DefaultBatteryCapMJ), 30, 1e-9)
	approx(t, p.EnergyMJ(p.MaxHz, time.Hour), DefaultBatteryCapMJ*0.30, 1)
	// 频率区间被夹取。
	if p.ClampHz(999) != p.MaxHz || p.ClampHz(0.01) != p.MinHz {
		t.Fatal("ClampHz 边界错误")
	}
}

// TestSweepIntervalEndpoints 划出可用区间并核对两端完整性与耗电差。
func TestSweepIntervalEndpoints(t *testing.T) {
	tr := NewDefaultPageStayTrace()
	if len(tr.Events) != 60 {
		t.Fatalf("轨迹应有 60 个特征，实为 %d", len(tr.Events))
	}
	// 确定性：同种子轨迹完全一致。
	tr2 := NewPageStayTrace(DefaultTraceSeed)
	for i := range tr.Events {
		if tr.Events[i] != tr2.Events[i] {
			t.Fatalf("轨迹不确定：事件 %d 不一致", i)
		}
	}

	prof := BenchmarkProfile()
	rows := Sweep(prof, tr, SweepGrid, DefaultBatteryCapMJ)
	if len(rows) != len(SweepGrid) {
		t.Fatalf("扫描行数不符：%d", len(rows))
	}
	// 相位期望完整率对频率单调不减。
	for i := 1; i < len(rows); i++ {
		if rows[i].Completeness < rows[i-1].Completeness-1e-12 {
			t.Fatalf("完整率非单调：%gHz=%.3f < %gHz=%.3f",
				rows[i].Hz, rows[i].Completeness, rows[i-1].Hz, rows[i-1].Completeness)
		}
	}

	iv := AnalyzeInterval(rows, prof, DefaultCompletenessTarget)
	if iv.LowHz != 20 {
		t.Fatalf("95%% 达标下端应为 20Hz，实为 %g（完整率 %.3f）", iv.LowHz, iv.LowRow.Completeness)
	}
	if iv.LowRow.Completeness < 0.95 {
		t.Fatalf("区间下端完整率应 ≥95%%，实为 %.3f", iv.LowRow.Completeness)
	}
	if iv.HighHz != 50 || iv.HighRow.Completeness < 1-1e-12 {
		t.Fatalf("饱和上端应为 50Hz/100%%，实为 %gHz/%.3f", iv.HighHz, iv.HighRow.Completeness)
	}
	if iv.HighRow.Guaranteed != len(tr.Events) {
		t.Fatalf("50Hz 时全部特征应任意相位必中，guaranteed=%d", iv.HighRow.Guaranteed)
	}
	// 区间两端耗电差为正且高端更耗电。
	if iv.Band.EnergyDeltaMJ <= 0 || iv.Band.EnergyRatio <= 1 {
		t.Fatalf("达标带两端耗电差异常：%+v", iv.Band)
	}
	// 全范围两端：1Hz 低完整、低耗电；100Hz 完整、恰好 30%。
	if iv.OuterMaxHz != 100 {
		t.Fatalf("全范围高端频率应为 100，实为 %g", iv.OuterMaxHz)
	}
	approx(t, iv.Outer.High.DrainPctPerHour, 30, 1e-9)
	if iv.Outer.EnergyRatio < 2.5 {
		t.Fatalf("全范围耗电比应约 2.67×，实为 %.3f", iv.Outer.EnergyRatio)
	}
	t.Logf("区间 [%g,%g]Hz：下端完整率 %.1f%% 掉电 %.2f%%/h；上端 %.1f%% 掉电 %.2f%%/h；全范围耗电比 %.2f×",
		iv.LowHz, iv.HighHz, iv.LowRow.Completeness*100, iv.LowRow.DrainPctPerHour,
		iv.HighRow.Completeness*100, iv.HighRow.DrainPctPerHour, iv.Outer.EnergyRatio)
}

// TestPolicyBatteryTiers 核对四档 × 场景的频率映射，低电量临界直接最低频。
func TestPolicyBatteryTiers(t *testing.T) {
	p := BenchmarkProfile()
	pol := NewBasePolicy(DefaultTiers(), DefaultSceneHz(), 16)
	cases := []struct {
		pct   float64
		scene Scene
		want  float64
		tier  TierName
	}{
		{100, ScenePageStay, 20, TierHigh},
		{80, SceneInteraction, 50, TierHigh},
		{50, SceneRunning, 50, TierHigh},
		{35, ScenePageStay, 20, TierMedium}, // 中档封顶 50，不压 20
		{35, SceneInteraction, 50, TierMedium},
		{20, SceneUnknown, 16, TierMedium},
		{15, ScenePageStay, 20, TierLow}, // 低档封顶 20
		{15, SceneInteraction, 20, TierLow},
		{10, SceneRunning, 20, TierLow},
		{9, ScenePageStay, 1, TierCritical}, // 临界直接最低
		{5, SceneInteraction, 1, TierCritical},
		{0, SceneUnknown, 1, TierCritical},
	}
	for _, c := range cases {
		plan := pol.Plan(p, c.pct, c.scene)
		if plan.Hz != c.want || plan.Tier.Name != c.tier {
			t.Errorf("pct=%.0f scene=%s：want %gHz/%s，got %gHz/%s",
				c.pct, c.scene, c.want, c.tier, plan.Hz, plan.Tier.Name)
		}
	}
}

// stubPolicy 是测试用的自定义 Policy，证明接口可被任意子类实现。
type stubPolicy struct{ hz float64 }

func (s stubPolicy) Plan(p Profile, _ float64, _ Scene) Plan {
	return Plan{Hz: s.hz, Tier: Tier{Name: TierHigh}}
}

// TestSubclassOverride 验证 GNSS 子类覆盖与自定义 Policy 注入。
func TestSubclassOverride(t *testing.T) {
	gnss := NewGNSSPolicy()
	prof := GNSSProfile()
	want := map[float64]float64{80: 1, 35: 0.5, 15: 0.2, 5: 0.1}
	for pct, hz := range want {
		plan := gnss.Plan(prof, pct, ScenePageStay)
		if plan.Hz != hz {
			t.Fatalf("GNSS pct=%.0f 应 %gHz，实为 %gHz", pct, hz, plan.Hz)
		}
	}
	// 临界档强制 Profile.MinHz（0.1），即使场景是跑步。
	if got := gnss.Plan(prof, 1, SceneRunning).Hz; got != prof.MinHz {
		t.Fatalf("GNSS 临界应落到 MinHz=%g，got %g", prof.MinHz, got)
	}
	// GNSSPolicy 可直接注入 Governor 工作。
	gov, err := NewGovernor(Config{Profile: prof, Policy: gnss, Grid: []float64{0.1, 0.2, 0.5, 1}})
	if err != nil {
		t.Fatal(err)
	}
	if d := gov.Update(time.Unix(0, 0), 80, ScenePageStay); d.AppliedHz != 1 {
		t.Fatalf("GNSS 启动应 1Hz，got %g", d.AppliedHz)
	}
	// 完全自定义的 Policy 实现同样可用；24Hz 不在档表，向下量化到 20Hz。
	custom, err := NewGovernor(Config{Profile: BenchmarkProfile(), Policy: stubPolicy{hz: 24}, Grid: DefaultGrid()})
	if err != nil {
		t.Fatal(err)
	}
	if d := custom.Update(time.Unix(0, 0), 100, ScenePageStay); d.AppliedHz != 20 {
		t.Fatalf("24Hz 应向下量化到支持档 20Hz，got %g", d.AppliedHz)
	}
	// 非法配置报错。
	if _, err := NewGovernor(Config{Profile: Profile{Name: "bad", MinHz: 10, MaxHz: 1}, Policy: stubPolicy{}}); err == nil {
		t.Fatal("频率区间非法应报错")
	}
	if _, err := NewGovernor(Config{Profile: BenchmarkProfile(), Policy: nil}); err == nil {
		t.Fatal("Policy 为空应报错")
	}
	if _, err := NewGovernor(Config{Profile: BenchmarkProfile(), Policy: stubPolicy{}, Grid: []float64{999}}); err == nil {
		t.Fatal("Grid 无落在区间内的档位应报错")
	}
}

// TestDebounceTiming 逐秒验证候选保持与冷却规则。
func TestDebounceTiming(t *testing.T) {
	cfg := DefaultGovernorConfig()
	cfg.DebounceUp = 4 * time.Second
	cfg.DebounceDown = 2 * time.Second
	cfg.Cooldown = 5 * time.Second
	gov, err := NewGovernor(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Unix(1700000000, 0)

	d := gov.Update(t0, 100, ScenePageStay)
	if !d.Changed || d.AppliedHz != 20 || len(gov.Events()) != 1 {
		t.Fatalf("启动应立即落档 20Hz：%+v events=%d", d, len(gov.Events()))
	}
	// t+1s 场景转交互：候选出现，但升频保持 4s 未到。
	d = gov.Update(t0.Add(time.Second), 100, SceneInteraction)
	if d.AppliedHz != 20 || !d.Pending || d.Changed {
		t.Fatalf("候选保持期内应仍为 20Hz 且 Pending：%+v", d)
	}
	gov.Update(t0.Add(2*time.Second), 100, SceneInteraction)
	d = gov.Update(t0.Add(4*time.Second), 100, SceneInteraction)
	if d.Changed || d.AppliedHz != 20 {
		t.Fatalf("t+4s 保持未满（候选起于 t+1s），不应切换：%+v", d)
	}
	// t+5s：保持满 4s 且距启动冷却满 5s -> 切换。
	d = gov.Update(t0.Add(5*time.Second), 100, SceneInteraction)
	if !d.Changed || d.AppliedHz != 50 || d.Reason != "scene" {
		t.Fatalf("t+5s 应切换到 50Hz：%+v", d)
	}
	evs := gov.Events()
	last := evs[len(evs)-1]
	if !last.At.Equal(t0.Add(5*time.Second)) || last.FromHz != 20 || last.ToHz != 50 {
		t.Fatalf("切换事件内容错误：%+v", last)
	}
}

// TestDebounceCandidateReset 验证候选目标反复变化时重新计时、抖动被吞。
func TestDebounceCandidateReset(t *testing.T) {
	cfg := DefaultGovernorConfig()
	cfg.DebounceUp = 4 * time.Second
	cfg.Cooldown = 0
	gov, _ := NewGovernor(cfg)
	t0 := time.Unix(0, 0)
	gov.Update(t0, 100, ScenePageStay)                       // init 20
	gov.Update(t0.Add(time.Second), 100, SceneInteraction)   // 候选 50 起于 t1
	gov.Update(t0.Add(2*time.Second), 100, ScenePageStay)    // 回到当前值，候选撤销
	gov.Update(t0.Add(3*time.Second), 100, SceneInteraction) // 新候选起于 t3
	if d := gov.Update(t0.Add(6*time.Second), 100, SceneInteraction); d.Changed {
		t.Fatal("新候选仅保持 3s，不应切换")
	}
	d := gov.Update(t0.Add(7*time.Second), 100, SceneInteraction)
	if !d.Changed || d.AppliedHz != 50 {
		t.Fatalf("候选重置后应在 t+7s 落地 50Hz：%+v", d)
	}
}

// TestCriticalBypass 临界电量直降绕过防抖与冷却。
func TestCriticalBypass(t *testing.T) {
	gov, err := NewGovernor(DefaultGovernorConfig())
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Unix(0, 0)
	gov.Update(t0, 100, ScenePageStay) // init 20，lastSwitch=t0
	// 仅过 100ms、冷却 5s 未到，电量直接进临界。
	d := gov.Update(t0.Add(100*time.Millisecond), 5, ScenePageStay)
	if !d.Changed || d.AppliedHz != 1 || d.Reason != "critical-battery" {
		t.Fatalf("临界电量应立即直降 1Hz：%+v", d)
	}
	// 持续临界不重复切换。
	d2 := gov.Update(t0.Add(200*time.Millisecond), 4, SceneInteraction)
	if d2.Changed || d2.AppliedHz != 1 {
		t.Fatalf("已在最低频不应再切换：%+v", d2)
	}
}

// TestFlapStress 用压力场景验证防抖对短时间反复切换的抑制。
func TestFlapStress(t *testing.T) {
	fast := RunFlapStress(2, 120, DefaultGovernorConfig())
	if fast.RawTargetChanges != 59 {
		t.Fatalf("2s 交替的原始目标变化应为 59，实为 %d", fast.RawTargetChanges)
	}
	if fast.AppliedSwitches != 1 {
		t.Fatalf("极端抖动下应只有启动 1 次切换，实为 %d", fast.AppliedSwitches)
	}
	if fast.MinAppliedHz != 20 || fast.MaxAppliedHz != 20 {
		t.Fatalf("抖动期间频率应锁在 20Hz，实为 %.0f–%.0f", fast.MinAppliedHz, fast.MaxAppliedHz)
	}
	slow := RunFlapStress(10, 120, DefaultGovernorConfig())
	if slow.RawTargetChanges != 11 || slow.AppliedSwitches != 12 {
		t.Fatalf("正常波动应全部落地：raw=%d applied=%d", slow.RawTargetChanges, slow.AppliedSwitches)
	}
}

// TestPageComparisonTwoX 验证固定最高频 vs 自适应一小时的 2 倍耗电结论。
func TestPageComparisonTwoX(t *testing.T) {
	cmp := ComparePageStay()
	approx(t, cmp.Fixed.DrainPct, 30, 0.01)
	if cmp.Adaptive.DrainPct < 14.5 || cmp.Adaptive.DrainPct > 15.6 {
		t.Fatalf("自适应掉电应约 15%%，实为 %.2f", cmp.Adaptive.DrainPct)
	}
	if cmp.DrainRatio < 1.9 || cmp.DrainRatio > 2.1 {
		t.Fatalf("耗电倍数应约 2.0，实为 %.3f", cmp.DrainRatio)
	}
	if cmp.Fixed.SwitchCount != 0 {
		t.Fatal("固定版不应有切换")
	}
	if cmp.Adaptive.SwitchCount != 11 {
		t.Fatalf("自适应版应有 11 次切换（init+10），实为 %d", cmp.Adaptive.SwitchCount)
	}
	if len(cmp.Fixed.Ticks) != 3600 || len(cmp.Adaptive.Ticks) != 3600 {
		t.Fatal("一小时应各有 3600 个逐秒快照")
	}
	// 电量轨迹单调不增。
	for i := 1; i < len(cmp.Adaptive.Ticks); i++ {
		if cmp.Adaptive.Ticks[i].BatteryPct > cmp.Adaptive.Ticks[i-1].BatteryPct+1e-9 {
			t.Fatal("自适应电量轨迹出现回升")
		}
	}
}

// TestLowBatteryFallback 验证低电量分档兜底与续航差异。
func TestLowBatteryFallback(t *testing.T) {
	low := CompareLowBattery()
	if low.Fixed.EmptyAtSec < 1790 || low.Fixed.EmptyAtSec > 1810 {
		t.Fatalf("15%% 起步固定版应约 30 分钟耗尽，实为 %ds", low.Fixed.EmptyAtSec)
	}
	if low.Adaptive.EmptyAtSec != -1 {
		t.Fatalf("自适应版一小时不应耗尽，emptyAt=%d", low.Adaptive.EmptyAtSec)
	}
	if low.Adaptive.EndBatteryPct < 2 || low.Adaptive.EndBatteryPct > 4 {
		t.Fatalf("自适应一小时后应剩约 2.56%%，实为 %.2f", low.Adaptive.EndBatteryPct)
	}
	criticalSeen := false
	for _, tk := range low.Adaptive.Ticks {
		if tk.Reason == "critical-battery" && tk.AppliedHz == 1 {
			criticalSeen = true
		}
	}
	if !criticalSeen {
		t.Fatal("低电量场景应出现 critical-battery 直降 1Hz")
	}

	end := RunLowBatteryEndurance(15, 6*3600)
	if end.FixedEmptyAtSec < 1790 || end.FixedEmptyAtSec > 1810 {
		t.Fatalf("续航长测固定耗尽时间异常：%d", end.FixedEmptyAtSec)
	}
	if end.AdaptiveEmptyAtSec < 4300 || end.AdaptiveEmptyAtSec > 4550 {
		t.Fatalf("自适应续航应约 4420s，实为 %d", end.AdaptiveEmptyAtSec)
	}
	if end.GainSec < 2500 {
		t.Fatalf("自适应应多撑约 2600s，实为 %d", end.GainSec)
	}
}

// TestTierMatrix 验证多传感器曲线矩阵与覆盖差异。
func TestTierMatrix(t *testing.T) {
	matrix := TierMatrix(PresetSensors(), ScenePageStay)
	if len(matrix) != 20 {
		t.Fatalf("5 传感器 × 4 档应有 20 行，实为 %d", len(matrix))
	}
	var gnssCritical *MatrixRow
	for i := range matrix {
		r := matrix[i]
		if strings.Contains(r.Sensor, "GNSS") && r.Tier == TierCritical {
			gnssCritical = &r
		}
	}
	if gnssCritical == nil || gnssCritical.PlannedHz != 0.1 {
		t.Fatalf("GNSS 临界档应 0.1Hz：%+v", gnssCritical)
	}
	// 同一传感器内，电量越低计划频率不应升高。
	for s := 0; s < 5; s++ {
		block := matrix[s*4 : (s+1)*4] // 电量代表值 80/35/15/5 对应档位高->临界
		for i := 1; i < len(block); i++ {
			if block[i].PlannedHz > block[i-1].PlannedHz+1e-9 {
				t.Fatalf("%s 降档后频率反升：%g -> %g", block[i].Sensor, block[i-1].PlannedHz, block[i].PlannedHz)
			}
		}
	}
}

// TestWriteArtifacts 验证三件产物可生成且内容自洽。
func TestWriteArtifacts(t *testing.T) {
	dir := t.TempDir()
	a := BuildAnalysis(time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC))
	if err := WriteArtifacts(dir, a); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"sensor-frequency.json", "sensor-frequency-report.md", "sensor-frequency.html"} {
		p := filepath.Join(dir, name)
		info, err := os.Stat(p)
		if err != nil {
			t.Fatalf("产物缺失 %s：%v", name, err)
		}
		if info.Size() == 0 {
			t.Fatalf("产物为空：%s", name)
		}
	}
	md, err := os.ReadFile(filepath.Join(dir, "sensor-frequency-report.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"[20, 50] Hz", "2.00", "critical-battery", "GNSSPolicy", "防抖"} {
		if !strings.Contains(string(md), want) {
			t.Fatalf("报告缺少关键内容：%s", want)
		}
	}
	html, err := os.ReadFile(filepath.Join(dir, "sensor-frequency.html"))
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{"<svg", "chart-comp", "chart-energy", "chart-traj-page", "chart-traj-low", "sensor-frequency"} {
		if !strings.Contains(h, want) {
			t.Fatalf("HTML 缺少关键标记：%s", want)
		}
	}
}
