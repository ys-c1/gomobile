package sensor

import (
	"time"
)

// DefaultGrid 是基准链路硬件支持的频率档（Hz），覆盖扫描网格里的关键操作点。
func DefaultGrid() []float64 {
	return []float64{1, 5, 10, 16, 20, 25, 32, 50, 100}
}

// DefaultGovernorConfig 是基准链路的默认治理配置：
// 锚定画像 + 标准四档策略 + 场景目标表 + 支持档量化 + 防抖参数。
func DefaultGovernorConfig() Config {
	return Config{
		Profile:      BenchmarkProfile(),
		Policy:       NewBasePolicy(DefaultTiers(), DefaultSceneHz(), 16),
		Grid:         DefaultGrid(),
		DebounceUp:   DefaultDebounceUp,
		DebounceDown: DefaultDebounceDown,
		Cooldown:     DefaultCooldown,
	}
}

// PageStayTimeline 构造 durationSec 秒的场景时间线：默认页面停留，
// 在 DefaultEpisodes 片段内切换为活跃交互。每秒一个场景采样点。
func PageStayTimeline(durationSec int) []Scene {
	tl := make([]Scene, durationSec)
	for i := range tl {
		tl[i] = ScenePageStay
	}
	for _, ep := range DefaultEpisodes() {
		for s := ep.StartSec; s < ep.StartSec+ep.DurSec && s < durationSec; s++ {
			tl[s] = SceneInteraction
		}
	}
	return tl
}

// Tick 是一秒模拟的快照。
type Tick struct {
	Sec        int     `json:"sec"`
	BatteryPct float64 `json:"batteryPct"`
	Scene      Scene   `json:"scene"`
	WantedHz   float64 `json:"wantedHz"`
	AppliedHz  float64 `json:"appliedHz"`
	Tier       string  `json:"tier"`
	Changed    bool    `json:"changed"`
	Reason     string  `json:"reason"`
	EnergyMJ   float64 `json:"energyMJ"`
}

// RunResult 是一次完整时长模拟的结果。
type RunResult struct {
	Strategy        string  `json:"strategy"`
	StartBatteryPct float64 `json:"startBatteryPct"`
	EndBatteryPct   float64 `json:"endBatteryPct"`
	DrainPct        float64 `json:"drainPct"`
	EnergyMJ        float64 `json:"energyMJ"`
	TimeAvgHz       float64 `json:"timeAvgHz"` // 按秒加权的实际生效频率均值
	SwitchCount     int     `json:"switchCount"`
	EmptyAtSec      int     `json:"emptyAtSec"` // -1 表示时段结束仍有余电
	DurationSec     int     `json:"durationSec"`
	Ticks           []Tick  `json:"ticks"`
}

// RunConfig 驱动一次一小时级别的逐秒模拟。
type RunConfig struct {
	Profile         Profile
	CapMJ           float64
	StartBatteryPct float64
	Timeline        []Scene
}

func capOf(capMJ float64) float64 {
	if capMJ <= 0 {
		return DefaultBatteryCapMJ
	}
	return capMJ
}

// RunFixed 模拟现状版本：频率按功能写死在 Profile.MaxHz，
// 不看场景、不看电量、没有防抖。
func RunFixed(cfg RunConfig) RunResult {
	capMJ := capOf(cfg.CapMJ)
	n := len(cfg.Timeline)
	res := RunResult{
		Strategy:        "fixed-max(写死最高频)",
		StartBatteryPct: cfg.StartBatteryPct,
		EmptyAtSec:      -1,
		DurationSec:     n,
		Ticks:           make([]Tick, 0, n),
	}
	bat := cfg.StartBatteryPct
	var energySum, hzSum float64
	for sec := 0; sec < n; sec++ {
		hz := cfg.Profile.MaxHz
		e := cfg.Profile.EnergyMJ(hz, time.Second)
		energySum += e
		hzSum += hz
		bat -= e / capMJ * 100
		tick := Tick{
			Sec: sec, BatteryPct: bat, Scene: cfg.Timeline[sec],
			WantedHz: hz, AppliedHz: hz, EnergyMJ: e,
		}
		if bat <= 0 {
			bat = 0
			tick.BatteryPct = 0
			res.EmptyAtSec = sec + 1
			res.Ticks = append(res.Ticks, tick)
			break
		}
		res.Ticks = append(res.Ticks, tick)
	}
	res.EndBatteryPct = bat
	res.DrainPct = cfg.StartBatteryPct - bat
	res.EnergyMJ = energySum
	if len(res.Ticks) > 0 {
		res.TimeAvgHz = hzSum / float64(len(res.Ticks))
	}
	return res
}

// RunAdaptive 模拟本方案：Governor 按场景+电量决策并防抖下发。
func RunAdaptive(cfg RunConfig, gov *Governor) RunResult {
	capMJ := capOf(cfg.CapMJ)
	n := len(cfg.Timeline)
	res := RunResult{
		Strategy:        "adaptive(场景+电量分档+防抖)",
		StartBatteryPct: cfg.StartBatteryPct,
		EmptyAtSec:      -1,
		DurationSec:     n,
		Ticks:           make([]Tick, 0, n),
	}
	base := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	bat := cfg.StartBatteryPct
	var energySum, hzSum float64
	for sec := 0; sec < n; sec++ {
		now := base.Add(time.Duration(sec) * time.Second)
		dec := gov.Update(now, bat, cfg.Timeline[sec])
		hz := dec.AppliedHz
		e := cfg.Profile.EnergyMJ(hz, time.Second)
		energySum += e
		hzSum += hz
		bat -= e / capMJ * 100
		tick := Tick{
			Sec: sec, BatteryPct: bat, Scene: cfg.Timeline[sec],
			WantedHz: dec.WantedHz, AppliedHz: hz,
			Tier: string(dec.Tier.Name), Changed: dec.Changed, Reason: dec.Reason,
			EnergyMJ: e,
		}
		if bat <= 0 {
			bat = 0
			tick.BatteryPct = 0
			res.EmptyAtSec = sec + 1
			res.Ticks = append(res.Ticks, tick)
			break
		}
		res.Ticks = append(res.Ticks, tick)
	}
	res.EndBatteryPct = bat
	res.DrainPct = cfg.StartBatteryPct - bat
	res.EnergyMJ = energySum
	res.SwitchCount = gov.SwitchCount()
	if len(res.Ticks) > 0 {
		res.TimeAvgHz = hzSum / float64(len(res.Ticks))
	}
	return res
}

// Comparison 是两版并排结果。
type Comparison struct {
	Scenario       string    `json:"scenario"`
	DurationSec    int       `json:"durationSec"`
	StartBattery   float64   `json:"startBatteryPct"`
	Fixed          RunResult `json:"fixed"`
	Adaptive       RunResult `json:"adaptive"`
	DrainRatio     float64   `json:"drainRatio"`    // 固定版掉电 / 自适应掉电
	EnergyRatio    float64   `json:"energyRatio"`   // 能耗比
	SavedDrainPct  float64   `json:"savedDrainPct"` // 少掉的电量百分点
	SavedEnergyMJ  float64   `json:"savedEnergyMJ"`
	RuntimeGainSec int       `json:"runtimeGainSec"` // 低电量场景下多撑的秒数（余电为 0 口径）
}

// ComparePageStay 跑标准的一小时页面停留并排对比（两版都从 100% 起步）。
func ComparePageStay() Comparison {
	tl := PageStayTimeline(3600)
	prof := BenchmarkProfile()
	fixed := RunFixed(RunConfig{Profile: prof, StartBatteryPct: 100, Timeline: tl})
	gov, err := NewGovernor(DefaultGovernorConfig())
	if err != nil {
		panic(err) // 配置为包内常量，不应失败
	}
	adaptive := RunAdaptive(RunConfig{Profile: prof, StartBatteryPct: 100, Timeline: tl}, gov)
	return buildComparison("页面停留一小时(100%起步)", 100, fixed, adaptive)
}

// CompareLowBattery 跑低电量起步（15%）的并排对比，验证分档兜底。
func CompareLowBattery() Comparison {
	tl := PageStayTimeline(3600)
	prof := BenchmarkProfile()
	const start = 15.0
	fixed := RunFixed(RunConfig{Profile: prof, StartBatteryPct: start, Timeline: tl})
	gov, err := NewGovernor(DefaultGovernorConfig())
	if err != nil {
		panic(err)
	}
	adaptive := RunAdaptive(RunConfig{Profile: prof, StartBatteryPct: start, Timeline: tl}, gov)
	return buildComparison("低电量起步(15%)一小时", start, fixed, adaptive)
}

func buildComparison(scenario string, start float64, fixed, adaptive RunResult) Comparison {
	c := Comparison{
		Scenario:      scenario,
		DurationSec:   3600,
		StartBattery:  start,
		Fixed:         fixed,
		Adaptive:      adaptive,
		SavedDrainPct: fixed.DrainPct - adaptive.DrainPct,
		SavedEnergyMJ: fixed.EnergyMJ - adaptive.EnergyMJ,
	}
	if adaptive.DrainPct > 0 {
		c.DrainRatio = fixed.DrainPct / adaptive.DrainPct
	}
	if adaptive.EnergyMJ > 0 {
		c.EnergyRatio = fixed.EnergyMJ / adaptive.EnergyMJ
	}
	return c
}

// FlapStressResult 是防抖压力测试结果：场景信号按 altSec 交替。
type FlapStressResult struct {
	DurationSec      int           `json:"durationSec"`
	AltSec           int           `json:"altSec"`
	RawTargetChanges int           `json:"rawTargetChanges"` // 策略期望本身的变化次数（无防抖口径）
	AppliedSwitches  int           `json:"appliedSwitches"`  // Governor 实际切换次数（含 init）
	Events           []SwitchEvent `json:"events"`
	MaxAppliedHz     float64       `json:"maxAppliedHz"`
	MinAppliedHz     float64       `json:"minAppliedHz"`
}

// RunFlapStress 用交替场景驱动 Governor：偶数段 PageStay(20Hz)，奇数段 Interaction(50Hz)。
func RunFlapStress(altSec, durationSec int, cfg Config) FlapStressResult {
	gov, err := NewGovernor(cfg)
	if err != nil {
		panic(err)
	}
	base := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	rawChanges := 0
	lastWanted := -1.0
	var maxHz, minHz float64
	for sec := 0; sec < durationSec; sec++ {
		var sc Scene
		if (sec/altSec)%2 == 0 {
			sc = ScenePageStay
		} else {
			sc = SceneInteraction
		}
		now := base.Add(time.Duration(sec) * time.Second)
		dec := gov.Update(now, 100, sc)
		if lastWanted >= 0 && dec.WantedHz != lastWanted {
			rawChanges++
		}
		lastWanted = dec.WantedHz
		if sec == 0 || dec.AppliedHz > maxHz {
			maxHz = dec.AppliedHz
		}
		if sec == 0 || dec.AppliedHz < minHz {
			minHz = dec.AppliedHz
		}
	}
	evs := gov.Events()
	return FlapStressResult{
		DurationSec:      durationSec,
		AltSec:           altSec,
		RawTargetChanges: rawChanges,
		AppliedSwitches:  gov.SwitchCount(),
		Events:           evs,
		MaxAppliedHz:     maxHz,
		MinAppliedHz:     minHz,
	}
}

// EnduranceResult 是低电量续航长测：把一小时场景时间线重复到 horizonSec，
// 看两版分别多久把电池耗尽（EmptyAtSec=-1 表示到 horizon 仍有余电）。
type EnduranceResult struct {
	HorizonSec         int     `json:"horizonSec"`
	StartBatteryPct    float64 `json:"startBatteryPct"`
	FixedEmptyAtSec    int     `json:"fixedEmptyAtSec"`
	AdaptiveEmptyAtSec int     `json:"adaptiveEmptyAtSec"`
	AdaptiveEndPct     float64 `json:"adaptiveEndPct"`
	GainSec            int     `json:"gainSec"` // adaptive 比 fixed 多撑的秒数；adaptive 未耗尽时为 -1
}

func repeatTimeline(base []Scene, totalSec int) []Scene {
	out := make([]Scene, totalSec)
	for i := 0; i < totalSec; i++ {
		out[i] = base[i%len(base)]
	}
	return out
}

// RunLowBatteryEndurance 从 15% 起步做最长 horizonSec 的续航对比。
func RunLowBatteryEndurance(startPct float64, horizonSec int) EnduranceResult {
	hour := PageStayTimeline(3600)
	tl := repeatTimeline(hour, horizonSec)
	prof := BenchmarkProfile()
	fixed := RunFixed(RunConfig{Profile: prof, StartBatteryPct: startPct, Timeline: tl})
	gov, err := NewGovernor(DefaultGovernorConfig())
	if err != nil {
		panic(err)
	}
	adaptive := RunAdaptive(RunConfig{Profile: prof, StartBatteryPct: startPct, Timeline: tl}, gov)
	res := EnduranceResult{
		HorizonSec:         horizonSec,
		StartBatteryPct:    startPct,
		FixedEmptyAtSec:    fixed.EmptyAtSec,
		AdaptiveEmptyAtSec: adaptive.EmptyAtSec,
		AdaptiveEndPct:     adaptive.EndBatteryPct,
		GainSec:            -1,
	}
	if fixed.EmptyAtSec > 0 && adaptive.EmptyAtSec > 0 {
		res.GainSec = adaptive.EmptyAtSec - fixed.EmptyAtSec
	}
	return res
}

// MatrixRow 是“传感器 × 电量档”的计划频率与耗电矩阵一行。
type MatrixRow struct {
	Sensor          string   `json:"sensor"`
	Tier            TierName `json:"tier"`
	TierLabel       string   `json:"tierLabel"`
	BatteryPct      float64  `json:"batteryPct"`
	Scene           Scene    `json:"scene"`
	PlannedHz       float64  `json:"plannedHz"`
	PowerMW         float64  `json:"powerMW"`
	DrainPctPerHour float64  `json:"drainPctPerHour"`
}

// TierMatrix 对每个传感器预设，在四个代表电量（80/35/15/5%）下求计划频率与耗电。
func TierMatrix(presets []SensorPreset, scene Scene) []MatrixRow {
	pcts := []float64{80, 35, 15, 5}
	rows := make([]MatrixRow, 0, len(presets)*len(pcts))
	for _, sp := range presets {
		for _, pct := range pcts {
			plan := sp.Policy.Plan(sp.Profile, pct, scene)
			rows = append(rows, MatrixRow{
				Sensor:          sp.Profile.Name,
				Tier:            plan.Tier.Name,
				TierLabel:       plan.Tier.String(),
				BatteryPct:      pct,
				Scene:           scene,
				PlannedHz:       plan.Hz,
				PowerMW:         sp.Profile.PowerMW(plan.Hz),
				DrainPctPerHour: sp.Profile.DrainPctPerHour(plan.Hz, DefaultBatteryCapMJ),
			})
		}
	}
	return rows
}
