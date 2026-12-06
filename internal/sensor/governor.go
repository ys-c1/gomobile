package sensor

import (
	"fmt"
	"sort"
	"sync"
	"time"

	"gomobile/internal/model"
)

// 默认防抖参数。短时间内场景/电量信号反复抖动时，
// 只有“候选频率持续保持”超过保持时长、且距上次切换超过冷却，才真正下发。
const (
	DefaultDebounceUp   = 4 * time.Second // 升频（更耗电）候选需保持 4s，慢升
	DefaultDebounceDown = 2 * time.Second // 降频（省电）候选保持 2s，快降但仍滤抖
	DefaultCooldown     = 5 * time.Second // 两次实际切换最小间隔
)

// SwitchEvent 记录一次真正下发的频率切换。
type SwitchEvent struct {
	At         time.Time
	FromHz     float64
	ToHz       float64
	Reason     string // init / scene / battery-tier / critical-battery
	BatteryPct float64
	Scene      Scene
	Tier       TierName
}

// Decision 是一次 Update 的结果。
type Decision struct {
	AppliedHz float64 // 当前真正生效的频率
	WantedHz  float64 // 策略给出的期望频率（已量化/夹区间）
	Tier      Tier
	Scene     Scene
	Changed   bool // 本次是否发生了实际切换
	Pending   bool // 期望与生效不一致、正在防抖等待
	Reason    string
}

// RateSink 是频率真正下发到传感器抽象的出口（测试里可换成计数桩）。
type RateSink func(hz float64, ev SwitchEvent)

// Config 是 Governor 的参数。
type Config struct {
	Profile      Profile
	Policy       Policy
	Grid         []float64     // 硬件支持的频率档；非空时把期望向下量化到最近档
	DebounceUp   time.Duration // 升频候选保持时长；0 用默认
	DebounceDown time.Duration // 降频候选保持时长；0 用默认
	Cooldown     time.Duration // 切换冷却；0 用默认
	Sink         RateSink      // 每次实际切换后的下发回调，可为 nil
}

// Governor 是带防抖的频率切换器。并发安全（移动端回调可能来自不同线程）。
type Governor struct {
	cfg Config

	mu sync.Mutex

	started       bool
	applied       float64
	lastTier      TierName
	lastSwitchAt  time.Time
	pendingWanted float64
	pendingSince  time.Time
	events        []SwitchEvent
}

// NewGovernor 建切换器并校验配置。
func NewGovernor(cfg Config) (*Governor, error) {
	if err := cfg.Profile.Validate(); err != nil {
		return nil, err
	}
	if cfg.Policy == nil {
		return nil, fmt.Errorf("%w: Policy 不能为空", model.ErrBadOption)
	}
	if cfg.DebounceUp <= 0 {
		cfg.DebounceUp = DefaultDebounceUp
	}
	if cfg.DebounceDown <= 0 {
		cfg.DebounceDown = DefaultDebounceDown
	}
	if cfg.Cooldown < 0 {
		return nil, fmt.Errorf("%w: Cooldown 不能为负", model.ErrBadOption)
	}
	if len(cfg.Grid) > 0 {
		grid := append([]float64(nil), cfg.Grid...)
		sort.Float64s(grid)
		filtered := grid[:0]
		for _, hz := range grid {
			if hz >= cfg.Profile.MinHz-1e-9 && hz <= cfg.Profile.MaxHz+1e-9 {
				filtered = append(filtered, cfg.Profile.ClampHz(hz))
			}
		}
		if len(filtered) == 0 {
			return nil, fmt.Errorf("%w: Grid 中没有落在 Profile 区间 [%v,%v] 的档位",
				model.ErrBadOption, cfg.Profile.MinHz, cfg.Profile.MaxHz)
		}
		cfg.Grid = filtered
	}
	return &Governor{cfg: cfg}, nil
}

// quantize 把期望频率向下量化到支持的档位（只请求硬件真支持的率，
// 且取不超过期望的最高档，省电方向安全）；无 Grid 时原样返回。
func (g *Governor) quantize(want float64) float64 {
	if len(g.cfg.Grid) == 0 {
		return want
	}
	picked := g.cfg.Grid[0]
	for _, hz := range g.cfg.Grid {
		if hz <= want+1e-9 {
			picked = hz
		} else {
			break
		}
	}
	return picked
}

// Update 喂入当前时间、电量百分比与场景，返回本次决策。
// 时间由调用方注入（模拟/测试可确定性驱动），Governor 自身不读时钟。
func (g *Governor) Update(now time.Time, batteryPct float64, scene Scene) Decision {
	g.mu.Lock()
	defer g.mu.Unlock()

	plan := g.cfg.Policy.Plan(g.cfg.Profile, batteryPct, scene)
	want := g.cfg.Profile.ClampHz(g.quantize(plan.Hz))
	dec := Decision{WantedHz: want, Tier: plan.Tier, Scene: scene, AppliedHz: g.applied}

	// 首次更新：启动落档，不经过防抖（设备启动时按当前场景/电量直接配置）。
	if !g.started {
		g.started = true
		g.applyLocked(now, want, "init", batteryPct, scene, plan.Tier)
		dec.AppliedHz = want
		dec.Changed = true
		dec.Reason = "init"
		g.lastTier = plan.Tier.Name
		return dec
	}

	if want == g.applied {
		// 期望回到当前值：撤销任何待决候选，抖动被吞掉。
		g.pendingWanted = 0
		g.pendingSince = time.Time{}
		dec.AppliedHz = g.applied
		dec.Reason = ""
		g.lastTier = plan.Tier.Name
		return dec
	}

	// 记录/刷新候选：候选目标变化时重新计时（这是防抖的核心）。
	if g.pendingWanted != want {
		g.pendingWanted = want
		g.pendingSince = now
	}
	hold := g.cfg.DebounceDown
	if want > g.applied {
		hold = g.cfg.DebounceUp
	}
	persisted := !g.pendingSince.IsZero() && !now.Before(g.pendingSince.Add(hold))
	cooled := g.lastSwitchAt.IsZero() || !now.Before(g.lastSwitchAt.Add(g.cfg.Cooldown))

	// 临界电量直降：安全规则优先，绕过防抖与冷却，立即到最低频率。
	criticalDrop := plan.Tier.ForceMin && want <= g.cfg.Profile.MinHz+1e-9 && want < g.applied
	if criticalDrop {
		reason := "critical-battery"
		g.applyLocked(now, want, reason, batteryPct, scene, plan.Tier)
		g.pendingWanted = 0
		g.pendingSince = time.Time{}
		dec.AppliedHz = want
		dec.Changed = true
		dec.Reason = reason
		g.lastTier = plan.Tier.Name
		return dec
	}

	if persisted && cooled {
		reason := "scene"
		if plan.Tier.Name != g.lastTier {
			reason = "battery-tier"
		}
		g.applyLocked(now, want, reason, batteryPct, scene, plan.Tier)
		g.pendingWanted = 0
		g.pendingSince = time.Time{}
		dec.AppliedHz = want
		dec.Changed = true
		dec.Reason = reason
		g.lastTier = plan.Tier.Name
		return dec
	}

	dec.Pending = true
	dec.Reason = "debounce-wait"
	g.lastTier = plan.Tier.Name
	return dec
}

// applyLocked 实际切换并记录事件、回调 Sink。调用时持有锁。
func (g *Governor) applyLocked(now time.Time, to float64, reason string, pct float64, sc Scene, tier Tier) {
	ev := SwitchEvent{
		At: now, FromHz: g.applied, ToHz: to, Reason: reason,
		BatteryPct: pct, Scene: sc, Tier: tier.Name,
	}
	g.applied = to
	g.lastSwitchAt = now
	g.events = append(g.events, ev)
	if g.cfg.Sink != nil {
		g.cfg.Sink(to, ev)
	}
}

// Rate 返回当前生效频率。
func (g *Governor) Rate() float64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.started {
		return 0
	}
	return g.applied
}

// SwitchCount 返回累计实际切换次数（含 init）。
func (g *Governor) SwitchCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.events)
}

// Events 返回切换事件的副本。
func (g *Governor) Events() []SwitchEvent {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]SwitchEvent, len(g.events))
	copy(out, g.events)
	return out
}

// Reset 清空状态（测试与场景复用时用）。
func (g *Governor) Reset() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.started = false
	g.applied = 0
	g.lastTier = ""
	g.lastSwitchAt = time.Time{}
	g.pendingWanted = 0
	g.pendingSince = time.Time{}
	g.events = nil
}
