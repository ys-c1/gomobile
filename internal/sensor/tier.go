package sensor

import "sort"

// TierName 是电量档位名。
type TierName string

const (
	TierHigh     TierName = "high"     // 电量充足
	TierMedium   TierName = "medium"   // 中等电量
	TierLow      TierName = "low"      // 低电量
	TierCritical TierName = "critical" // 临界电量
)

// Tier 是一个电量分档。区间语义：按 MinPct 从高到低匹配，
// 第一个满足 batteryPct >= MinPct 的档位即命中（MinPct=0 的 critical 兜底）。
type Tier struct {
	Name     TierName
	MinPct   float64 // 进入该档的电量下界（含），百分比
	CapHz    float64 // 该档对场景目标频率的上限；0 表示不额外封顶
	ForceMin bool    // true 时直接把频率压到 Profile.MinHz（低电量兜底）
}

// String 返回中文档位说明。
func (t Tier) String() string {
	switch t.Name {
	case TierHigh:
		return "电量充足(≥50%)"
	case TierMedium:
		return "中等电量(20–50%)"
	case TierLow:
		return "低电量(10–20%)"
	case TierCritical:
		return "临界电量(<10%)"
	}
	return string(t.Name)
}

// DefaultTiers 是标准四档降级表：
//
//	≥50%      不封顶，按场景完整率目标走
//	20–50%    封顶 50Hz（完整率饱和点，再高不买数据）
//	10–20%    封顶 20Hz（页面停留达标下限）
//	<10%      直接降到传感器最低频率
//
// 注意 CapHz 是针对基准运动链路（1–100Hz）标定的绝对值；
// 别的传感器应使用自己的档位表或覆盖 Policy（见 GNSSPolicy）。
func DefaultTiers() []Tier {
	return []Tier{
		{Name: TierHigh, MinPct: 50, CapHz: 0},
		{Name: TierMedium, MinPct: 20, CapHz: 50},
		{Name: TierLow, MinPct: 10, CapHz: 20},
		{Name: TierCritical, MinPct: 0, CapHz: 0, ForceMin: true},
	}
}

// GyroTiers 陀螺仪分档：曲线更陡，中电量就把上限压到 50Hz。
func GyroTiers() []Tier {
	return []Tier{
		{Name: TierHigh, MinPct: 50, CapHz: 200},
		{Name: TierMedium, MinPct: 20, CapHz: 50},
		{Name: TierLow, MinPct: 10, CapHz: 20},
		{Name: TierCritical, MinPct: 0, CapHz: 0, ForceMin: true},
	}
}

// HRTiers 心率分档：PPG 耗电主要在 LED，低电量直接降到 1Hz 脉冲档。
func HRTiers() []Tier {
	return []Tier{
		{Name: TierHigh, MinPct: 50, CapHz: 50},
		{Name: TierMedium, MinPct: 20, CapHz: 25},
		{Name: TierLow, MinPct: 10, CapHz: 5},
		{Name: TierCritical, MinPct: 0, CapHz: 0, ForceMin: true},
	}
}

// Plan 是一次策略决策的纯结果（防抖之前的“期望频率”）。
type Plan struct {
	Hz   float64 // 期望频率（已夹到 Profile 区间）
	Tier Tier    // 命中的电量档
}

// Policy 是频率决策策略接口。
//
// 子类化方式有两种：
//  1. 直接实现本接口，注入 Governor（适合完全不同的决策逻辑）；
//  2. 嵌入 *BasePolicy 并重写 Plan（Go 里的模板方法/子类覆盖，见 GNSSPolicy）。
type Policy interface {
	Plan(p Profile, batteryPct float64, scene Scene) Plan
}

// BasePolicy 是默认的“电量分档 × 场景目标”策略，可被嵌入覆盖。
type BasePolicy struct {
	Tiers     []Tier            // 电量档位表
	SceneHz   map[Scene]float64 // 场景目标频率
	DefaultHz float64           // 场景表缺失时的兜底目标
}

// NewBasePolicy 建默认策略，并把档位按 MinPct 降序整理。
func NewBasePolicy(tiers []Tier, sceneHz map[Scene]float64, defaultHz float64) *BasePolicy {
	ts := append([]Tier(nil), tiers...)
	sort.SliceStable(ts, func(i, j int) bool { return ts[i].MinPct > ts[j].MinPct })
	if defaultHz <= 0 {
		defaultHz = 16
	}
	return &BasePolicy{Tiers: ts, SceneHz: sceneHz, DefaultHz: defaultHz}
}

// TierFor 返回电量百分比命中的档位。
func (p *BasePolicy) TierFor(batteryPct float64) Tier {
	for _, t := range p.Tiers { // 已按 MinPct 降序
		if batteryPct >= t.MinPct {
			return t
		}
	}
	return p.Tiers[len(p.Tiers)-1]
}

// SceneTarget 返回场景目标频率。
func (p *BasePolicy) SceneTarget(scene Scene) float64 {
	if hz, ok := p.SceneHz[scene]; ok && hz > 0 {
		return hz
	}
	return p.DefaultHz
}

// Plan 实现 Policy：场景目标先取数，再被电量档封顶/强制最低。
func (p *BasePolicy) Plan(prof Profile, batteryPct float64, scene Scene) Plan {
	tier := p.TierFor(batteryPct)
	hz := p.SceneTarget(scene)
	if tier.ForceMin {
		hz = prof.MinHz // 低电量直接降到最低频率
	}
	if tier.CapHz > 0 && hz > tier.CapHz {
		hz = tier.CapHz
	}
	return Plan{Hz: prof.ClampHz(hz), Tier: tier}
}

// GNSSPolicy 演示“分档被子类覆盖”：GNSS 的频率区间只有 0.1~1Hz、
// 耗电曲线以射频固定开销为主，通用表的 20/50Hz 封顶对它毫无意义。
// 它嵌入 *BasePolicy 复用档位匹配，只重写 Plan 的频率映射。
type GNSSPolicy struct {
	*BasePolicy
	// TierHz 是 GNSS 专属的各档频率（Hz）。
	TierHz map[TierName]float64
}

// NewGNSSPolicy 建 GNSS 专属策略。
func NewGNSSPolicy() *GNSSPolicy {
	return &GNSSPolicy{
		BasePolicy: NewBasePolicy(DefaultTiers(), map[Scene]float64{
			ScenePageStay: 0.5, SceneInteraction: 1, SceneWalking: 1,
			SceneRunning: 1, SceneDriving: 1, SceneUnknown: 0.5,
		}, 0.5),
		TierHz: map[TierName]float64{
			TierHigh:     1.0, // 电量足：1Hz 连续定位
			TierMedium:   0.5, // 中等：2 秒一次修复
			TierLow:      0.2, // 低：5 秒一次
			TierCritical: 0.1, // 临界：10 秒一次（Profile.MinHz）
		},
	}
}

// Plan 覆盖 BasePolicy.Plan：频率只由电量档决定（场景在 GNSS 上
// 主要改变定位精度/辅助，而不是采样率），临界档仍落到 Profile.MinHz。
func (p *GNSSPolicy) Plan(prof Profile, batteryPct float64, scene Scene) Plan {
	tier := p.TierFor(batteryPct)
	hz, ok := p.TierHz[tier.Name]
	if !ok || hz <= 0 {
		hz = p.DefaultHz
	}
	if tier.ForceMin {
		hz = prof.MinHz
	}
	return Plan{Hz: prof.ClampHz(hz), Tier: tier}
}
