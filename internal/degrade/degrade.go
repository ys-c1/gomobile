// Package degrade 生成权限撤销后的降级序列。
//
// 撤销一个权限不能把所有功能一起关掉——核心功能会被外围功能连坐。
// 序列必须满足依赖偏序：依赖方在被依赖方之前降级（先摘叶子再砍根），
// 同一可降级层级里优先降级外围功能，把核心功能放到最后。
// 重新授权时按逆序恢复，恢复顺序天然满足「先恢复被依赖方」。
package degrade

import (
	"fmt"
	"sort"

	"gomobile/internal/model"
	"gomobile/internal/perm"
)

// 功能层级：数字越大越外围，越早降级。
const (
	TierCore    = 0 // 核心能力，最后降级、最先恢复
	TierService = 1 // 基于核心能力构建的服务
	TierPeriph  = 2 // 外围体验，最先降级
)

// Location 是定位权限名，降级计划默认绑定它。
const Location = "location"

// Feature 是一个受定位权限保护的功能。
type Feature struct {
	Name string
	// Tier 越小越核心；同层级按名字排序，保证序列确定。
	Tier int
	// Deps 是该功能依赖的其他功能；依赖方必须先降级。
	Deps []string
}

// Plan 是一张功能依赖图与对应的降级规划。
type Plan struct {
	permName string
	feats    map[string]*Feature
}

// NewPlan 建一张绑定到某权限的降级计划。
func NewPlan(permName string) *Plan {
	return &Plan{permName: permName, feats: map[string]*Feature{}}
}

// Add 登记一个功能。层级不能为负，依赖必须已登记且不能依赖自身。
func (p *Plan) Add(f Feature) error {
	if f.Name == "" || f.Tier < 0 {
		return fmt.Errorf("%w: 功能名空或层级为负", model.ErrBadOption)
	}
	if _, dup := p.feats[f.Name]; dup {
		return fmt.Errorf("%w: 功能 %s 重复登记", model.ErrBadOption, f.Name)
	}
	for _, d := range f.Deps {
		if d == f.Name {
			return fmt.Errorf("%w: 功能 %s 依赖自身", model.ErrBadOption, f.Name)
		}
		if _, ok := p.feats[d]; !ok {
			return fmt.Errorf("%w: 功能 %s 依赖未登记的 %s", model.ErrBadOption, f.Name, d)
		}
	}
	p.feats[f.Name] = &f
	return nil
}

// PermName 返回计划绑定的权限。
func (p *Plan) PermName() string { return p.permName }

// Order 返回降级序列。
//
// 在「依赖方先于被依赖方」的偏序约束下做 Kahn 拓扑排序：
// 就绪集合里始终先挑层级最外围（Tier 最大）的，同层级按名字排，
// 因此外围功能先降，核心功能最后降；偏序是硬约束，层级只在不违反偏序时生效。
// 图里有环则返回 model.ErrCycle。
func (p *Plan) Order() ([]string, error) {
	// 依赖边 x -> d 表示「x 依赖 d」，降级约束是依赖方 x 必须先于 d 降级。
	// indeg[d] 统计 d 被多少个功能依赖（d 的入边数）：入度为 0 的节点
	// 没有任何功能挡在它前面，即依赖图叶子，最先降级。
	// 每降级一个功能 x，就给它依赖的每个 d 减压。
	indeg := make(map[string]int, len(p.feats))
	ready := make([]string, 0, len(p.feats))
	for name, f := range p.feats {
		if _, seen := indeg[name]; !seen {
			indeg[name] = 0
		}
		for _, d := range f.Deps {
			indeg[d]++
		}
	}
	for name, n := range indeg {
		if n == 0 {
			ready = append(ready, name)
		}
	}
	p.sortReady(ready)

	order := make([]string, 0, len(p.feats))
	for len(ready) > 0 {
		name := ready[0]
		ready = ready[1:]
		order = append(order, name)
		for _, d := range p.feats[name].Deps {
			indeg[d]--
			if indeg[d] == 0 {
				ready = append(ready, d)
				p.sortReady(ready)
			}
		}
	}
	if len(order) != len(p.feats) {
		return nil, model.ErrCycle
	}
	return order, nil
}

// sortReady 让就绪集合按「外围优先、同层名字序」排列。
// 能同时就绪的功能之间没有偏序约束，此时层级才作为偏好介入：
// 先降外围（Tier 大），把核心（Tier 小）尽量往后压。
func (p *Plan) sortReady(ready []string) {
	sort.Slice(ready, func(i, j int) bool {
		a, b := p.feats[ready[i]], p.feats[ready[j]]
		if a.Tier != b.Tier {
			return a.Tier > b.Tier
		}
		return a.Name < b.Name
	})
}

// Validate 校验一个序列满足依赖偏序：每个功能都排在它依赖的功能前面。
func (p *Plan) Validate(seq []string) error {
	if len(seq) != len(p.feats) {
		return fmt.Errorf("%w: 序列长度 %d 与功能数 %d 不符", model.ErrBadOption, len(seq), len(p.feats))
	}
	pos := make(map[string]int, len(seq))
	for i, name := range seq {
		if _, ok := p.feats[name]; !ok {
			return fmt.Errorf("%w: 序列含未登记功能 %s", model.ErrBadOption, name)
		}
		if _, dup := pos[name]; dup {
			return fmt.Errorf("%w: 功能 %s 在序列中重复", model.ErrBadOption, name)
		}
		pos[name] = i
	}
	for name, f := range p.feats {
		for _, d := range f.Deps {
			if pos[name] >= pos[d] {
				return fmt.Errorf("%w: %s 必须先于其依赖 %s 降级", model.ErrBadOption, name, d)
			}
		}
	}
	return nil
}

// DefaultLocationPlan 是定位权限撤销的默认降级计划：
// 外围体验先降，定位之上的服务次之，定位核心能力最后降。
func DefaultLocationPlan() *Plan {
	p := NewPlan(Location)
	// 登记顺序即「被依赖方先登记」，Add 会校验依赖已存在。
	mustAdd := func(f Feature) {
		if err := p.Add(f); err != nil {
			panic(err)
		}
	}
	mustAdd(Feature{Name: "location-core", Tier: TierCore})
	mustAdd(Feature{Name: "nearby-search", Tier: TierService, Deps: []string{"location-core"}})
	mustAdd(Feature{Name: "geo-fence", Tier: TierService, Deps: []string{"location-core"}})
	mustAdd(Feature{Name: "arrival-alert", Tier: TierPeriph, Deps: []string{"geo-fence", "location-core"}})
	mustAdd(Feature{Name: "location-share", Tier: TierPeriph, Deps: []string{"location-core"}})
	mustAdd(Feature{Name: "nearby-recommend", Tier: TierPeriph, Deps: []string{"nearby-search", "location-core"}})
	mustAdd(Feature{Name: "weather-card", Tier: TierPeriph, Deps: []string{"location-core"}})
	return p
}

// Step 是降级/恢复过程中的一步。Down=true 表示降级，false 表示恢复。
type Step struct {
	Feature string
	Down    bool
}

// Degrader 把降级计划绑到权限状态机上：权限撤销时按序降级，重新授权时逆序恢复。
type Degrader struct {
	plan   *Plan
	down   []string
	up     []string
	active map[string]bool
	step   func(Step)
	cancel func()
}

// Bind 订阅权限状态并返回驱动器。订阅会立刻回放当前状态：
// 绑定时权限已撤销，回放即执行一次完整降级，绿点不必等到下一次变更。
func Bind(m *perm.Machine, p *Plan) (*Degrader, error) {
	down, err := p.Order()
	if err != nil {
		return nil, err
	}
	up := make([]string, len(down))
	for i, name := range down {
		up[len(down)-1-i] = name
	}
	d := &Degrader{
		plan:   p,
		down:   down,
		up:     up,
		active: make(map[string]bool, len(down)),
	}
	for _, name := range down {
		d.active[name] = true
	}
	d.cancel = m.Subscribe(p.PermName(), d.onPerm)
	return d, nil
}

func (d *Degrader) onPerm(st model.PermState) {
	switch st {
	case model.Denied, model.Restricted:
		d.apply(d.down, true)
	case model.Granted:
		d.apply(d.up, false)
	}
}

// apply 按给定序列推进，跳过已处于目标状态的功能。
func (d *Degrader) apply(seq []string, down bool) {
	for _, name := range seq {
		if d.active[name] == !down {
			continue
		}
		d.active[name] = !down
		if d.step != nil {
			d.step(Step{Feature: name, Down: down})
		}
	}
}

// OnStep 注册每一步的回调，用于停采样、灭绿点或恢复能力。
func (d *Degrader) OnStep(fn func(Step)) { d.step = fn }

// Active 返回功能当前是否可用。
func (d *Degrader) Active(name string) bool { return d.active[name] }

// DownSeq 返回降级序列的副本。
func (d *Degrader) DownSeq() []string { return append([]string(nil), d.down...) }

// UpSeq 返回恢复序列的副本。
func (d *Degrader) UpSeq() []string { return append([]string(nil), d.up...) }

// Close 取消权限订阅。
func (d *Degrader) Close() {
	if d.cancel != nil {
		d.cancel()
	}
}
