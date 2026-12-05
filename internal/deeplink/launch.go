package deeplink

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"gomobile/internal/model"
)

// ErrNoIntent 表示进程还没有接收过任何启动参数。
var ErrNoIntent = errors.New("尚无启动意图")

// ErrFlowNotRetained 表示该流程状态可从服务端重建，按保留边界不进入本地保留集。
var ErrFlowNotRetained = errors.New("流程状态可从服务端重建，不纳入本地保留")

// TargetKey 是深链指向的页面身份：host + path。
// 商品标识在 path 段（如 /item/42），换推第二条商品时 TargetKey 必然变化，
// 因此导航该打开谁只应看当前 Intent 的 TargetKey。
func (l *Link) TargetKey() string {
	if l == nil {
		return ""
	}
	p := l.Path
	if p == "" {
		p = "/"
	}
	return l.Host + p
}

// Intent 是一次启动/回前台事件携带的导航意图，由本次深链实时解析得到。
// 冷启动与热启动都产生 Intent；二者的区别只在 Launcher 是不是第一次接收。
// Intent 一经接收即视为不可变，调用方不要对 Current().Link 再做 Merge。
type Intent struct {
	Seq        int64     // 进程内单调递增的接收序号，第一次为 1
	Raw        string    // 原生层传来的深链原文
	Link       *Link     // 解析结果
	ReceivedAt time.Time // 接收时间
	Cold       bool      // Seq==1：进程新建后的首次接收（冷启动路径）
}

// Warm 表示这是同一进程内的后续接收，即热启动路径。
func (in *Intent) Warm() bool { return in != nil && !in.Cold }

// Target 返回本次意图要求打开的页面身份。
func (in *Intent) Target() string {
	if in == nil || in.Link == nil {
		return ""
	}
	return in.Link.TargetKey()
}

// FlowSlot 是跨启动保留的一段未完成流程状态。
// 它与导航意图分属两个命名空间：保留状态永远不会被合并进 Link.Params。
type FlowSlot struct {
	Key       string    // 槽位名，必须在 FlowPolicy 白名单内
	Value     string    // 状态值（由业务层序列化）
	Scope     string    // 绑定的页面 TargetKey；空串表示与具体目标无关的全局状态
	IntentSeq int64     // 写入时所属的意图序号
	UpdatedAt time.Time // 最近写入时间
}

// SlotPolicy 描述一个流程状态槽位的保留边界。
type SlotPolicy struct {
	// Rebuildable 为 true 表示该状态能在需要时从服务端重建
	// （登录态、购物车、订单进度等）。这类状态不进本地保留集，
	// 新意图到达后由业务层重新拉取——能重建的不必留。
	Rebuildable bool
	// BindTarget 为 true 表示状态数据绑定某个具体页面/商品
	// （例如按商品填写的下单草稿）。新意图目标切换时必须清退，
	// 否则旧意图会借保留状态从侧门回流，表现为“点第二条推送却打开第一条商品”。
	BindTarget bool
}

// FlowPolicy 是允许跨启动保留的状态集合——一张显式白名单。
// 集合边界由“能否从服务端重建”决定：可重建的槽位策略标记 Rebuildable，
// SaveFlow 会拒绝保留；只有不可重建的本地状态才真正落进 flow。
type FlowPolicy struct {
	slots map[string]SlotPolicy
	// EvictScopeMismatch 为 true 时，新意图目标与绑定槽位的 Scope 不一致，
	// 自动清退 BindTarget 槽位（默认策略）。
	EvictScopeMismatch bool
}

// DefaultFlowPolicy 给出与本业务匹配的最小保留集：
// 只留服务端没有副本、且不携带旧导航目标的本地输入；
// 绑定具体商品的草稿单独按目标作用域管理；服务端权威状态一律不保留。
func DefaultFlowPolicy() FlowPolicy {
	return FlowPolicy{
		EvictScopeMismatch: true,
		slots: map[string]SlotPolicy{
			// 用户已输入但未提交的反馈文本：服务端无副本，必须跨启动保留；
			// 与具体商品无关，用全局作用域。
			"draft.feedback": {Rebuildable: false},
			// 下单页未完成草稿（备注、本地自选项等）：不可从服务端重建，
			// 但绑定具体商品，换品推送到达时按作用域清退。
			"draft.checkout": {Rebuildable: false, BindTarget: true},
			// 登录态/会话：服务端可重建（令牌、账户接口），不保留。
			"session.auth": {Rebuildable: true},
			// 购物车：服务端权威，可重建，不保留。
			"cart": {Rebuildable: true},
			// 订单进度：服务端权威，可重建，不保留。
			"order.progress": {Rebuildable: true},
		},
	}
}

// WithSlot 增加或覆盖一个槽位策略，返回新的策略（不修改接收者）。
func (p FlowPolicy) WithSlot(key string, sp SlotPolicy) FlowPolicy {
	m := make(map[string]SlotPolicy, len(p.slots)+1)
	for k, v := range p.slots {
		m[k] = v
	}
	m[key] = sp
	p.slots = m
	return p
}

// Slot 查一个槽位的策略。
func (p FlowPolicy) Slot(key string) (SlotPolicy, bool) {
	sp, ok := p.slots[key]
	return sp, ok
}

// RebuildableKeys 返回策略中所有可从服务端重建的槽位名。
// 一次新意图接收后，业务层应按这份清单重新拉取状态。
func (p FlowPolicy) RebuildableKeys() []string {
	var out []string
	for k, sp := range p.slots {
		if sp.Rebuildable {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// LaunchResult 是一次启动接收的处置结果。
type LaunchResult struct {
	Intent  *Intent
	Warm    bool     // true=同进程内后续接收（热启动）；false=首次接收（冷启动）
	Evicted []string // 因目标切换被清退的绑定槽位 key（已排序）
}

// Launcher 是进程内唯一的启动意图持有者，随 Device 在进程内只建一次。
//
// 修复前的缺陷形态是“首次写入、之后复用”：第一条推送解析出的 Link 被缓存，
// 热启动（onNewIntent / continueUserActivity）带来的新参数没有覆盖它，
// 于是点第二条推送仍打开第一条商品。
//
// 本类型的不变量：
//  1. 每次 Accept 都用本次深链重新解析并整体替换 current——启动参数每次覆盖；
//  2. 导航目标 Target/OpenLink 只从 current 读取，与 flow 命名空间完全隔离；
//  3. 跨启动保留的只有策略白名单内、不可服务端重建的流程槽位，
//     且绑定旧目标的槽位在换目标时被清退。
//
// 保留项越多，携带旧意图残留的面越大；白名单 + 作用域清退就是把这个面压到最小。
type Launcher struct {
	mu     sync.Mutex
	policy FlowPolicy
	seq    int64
	cur    *Intent
	flow   map[string]FlowSlot
}

// NewLauncher 建启动协调器。传入零值 FlowPolicy 时退化为空白名单（默认拒绝保留）。
func NewLauncher(policy FlowPolicy) *Launcher {
	if policy.slots == nil {
		policy.slots = map[string]SlotPolicy{}
	}
	return &Launcher{policy: policy, flow: map[string]FlowSlot{}}
}

// Accept 接收一次启动参数（深链原文）。
// 冷启动与热启动走同一个入口：解析成功后新 Intent 整体替换上一个，
// 并对保留流程做一次作用域对账。解析失败返回错误且不改动上一个有效意图。
func (l *Launcher) Accept(raw string, at time.Time) (LaunchResult, error) {
	link, err := Parse(raw)
	if err != nil {
		return LaunchResult{}, err
	}
	raw = strings.TrimSpace(raw)

	l.mu.Lock()
	defer l.mu.Unlock()

	l.seq++
	in := &Intent{Seq: l.seq, Raw: raw, Link: link, ReceivedAt: at, Cold: l.seq == 1}
	l.cur = in // 整体覆盖：不做“已存在就不写”的合并

	var evicted []string
	if l.policy.EvictScopeMismatch {
		target := in.Target()
		for key, slot := range l.flow {
			if slot.Scope == "" {
				continue
			}
			sp := l.policy.slots[key]
			if sp.BindTarget && slot.Scope != target {
				delete(l.flow, key)
				evicted = append(evicted, key)
			}
		}
		sort.Strings(evicted)
	}

	return LaunchResult{Intent: in, Warm: in.Warm(), Evicted: evicted}, nil
}

// Current 返回当前意图；从未接收时返回 nil。调用方不应修改返回值。
func (l *Launcher) Current() *Intent {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cur
}

// Target 返回当前意图要求打开的页面身份；无意图时返回空串。
// 这是导航路由的唯一依据，不读取任何保留流程状态。
func (l *Launcher) Target() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cur.Target()
}

// OpenLink 返回当前应打开的深链；从未接收时返回 ErrNoIntent。
func (l *Launcher) OpenLink() (*Link, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cur == nil {
		return nil, ErrNoIntent
	}
	return l.cur.Link, nil
}

// SaveFlow 保存一个与具体目标无关的流程状态槽位（全局作用域）。
func (l *Launcher) SaveFlow(key, value string, at time.Time) error {
	return l.saveFlow(key, value, "", at)
}

// SaveScopedFlow 保存绑定到“当前意图目标”的流程状态（如某商品的下单草稿）。
// 必须先 Accept 过至少一次启动。
func (l *Launcher) SaveScopedFlow(key, value string, at time.Time) error {
	l.mu.Lock()
	scope := l.cur.Target()
	l.mu.Unlock()
	if scope == "" {
		return fmt.Errorf("%w: 尚无启动意图，无法绑定流程作用域", model.ErrBadOption)
	}
	return l.saveFlow(key, value, scope, at)
}

func (l *Launcher) saveFlow(key, value, scope string, at time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	sp, ok := l.policy.slots[key]
	if !ok {
		return fmt.Errorf("%w: 流程槽位 %q 未在保留白名单中声明", model.ErrBadOption, key)
	}
	if sp.Rebuildable {
		return fmt.Errorf("%w: %s 可由服务端重建，不应在本地保留", ErrFlowNotRetained, key)
	}
	l.flow[key] = FlowSlot{
		Key: key, Value: value, Scope: scope, IntentSeq: l.seq, UpdatedAt: at,
	}
	return nil
}

// Flow 取一个保留槽位的副本。
func (l *Launcher) Flow(key string) (FlowSlot, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, ok := l.flow[key]
	return s, ok
}

// FlowValue 取一个保留槽位的值。
func (l *Launcher) FlowValue(key string) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, ok := l.flow[key]
	return s.Value, ok
}

// FlowSnapshot 返回全部保留槽位的副本，供业务层恢复未完成流程。
func (l *Launcher) FlowSnapshot() map[string]FlowSlot {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make(map[string]FlowSlot, len(l.flow))
	for k, v := range l.flow {
		out[k] = v
	}
	return out
}

// FlowLen 返回当前保留槽位数。
func (l *Launcher) FlowLen() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.flow)
}

// DeleteFlow 删除一个槽位（流程完成或放弃后调用），返回是否存在。
func (l *Launcher) DeleteFlow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.flow[key]; !ok {
		return false
	}
	delete(l.flow, key)
	return true
}

// ClearFlow 清空全部保留流程（例如账号切换）。
func (l *Launcher) ClearFlow() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.flow = map[string]FlowSlot{}
}
