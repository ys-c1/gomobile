// Package lifecycle 为移动端页面的异步回调提供代次级判活。
//
// 事故背景：后台任务（桥接回包、权限结果、定位采样等）完成时，宿主页面可能
// 已经销毁，甚至已经重建为一个新实例；回调若仍直接刷新界面，就会访问已被
// 原生层回收的视图——表现为偶发崩溃，而 Go 代码里并没有空指针。
//
// 模型与题目结论一一对应：
//
//   - Guard 是一个页面槽位的判活器，用 epoch（代次）区分页面实例，第一代从 1 开始；
//   - Register 登记一个“页面销毁后仍可能完成”的异步任务回调，返回 Token；
//     所有未结算登记构成“必须判活的回调集合”，其基数 Outstanding 即
//     “在页面销毁后仍可能完成的异步任务数”；
//   - 回调完成时调用 Fire（或用 Wrap 拿到闭包）：只有令牌属于当前代且页面处于
//     Active 时才执行回调体（更新界面）；
//   - Destroy 把当前代置为 Destroyed：本代迟到回调按 ReasonDestroyed 丢弃；
//   - Recreate 递增代次并回到 Active：旧代令牌此后完成时按 ReasonStale 丢弃，
//     即“重建后的旧回调应丢弃而不是补发”——本包不保存回调体，也没有重放队列；
//   - 每次丢弃都计入 Stats 并在 DropLog 中留一条元数据记录，支撑“销毁前后
//     两类回调”的统计与日志排查。
//
// Guard 的方法均可并发调用；回调体在判活锁之外执行，避免界面逻辑阻塞判活。
package lifecycle

import (
	"sort"
	"sync"
	"time"
)

// Phase 是页面当前代的存活阶段。
type Phase int

const (
	// PhaseActive 表示当前代页面存活，判活通过的回调可以更新界面。
	PhaseActive Phase = iota
	// PhaseDestroyed 表示当前代页面已销毁，本代迟到回调必须丢弃。
	PhaseDestroyed
)

// String 便于日志输出。
func (p Phase) String() string {
	switch p {
	case PhaseActive:
		return "active"
	case PhaseDestroyed:
		return "destroyed"
	default:
		return "unknown"
	}
}

// Reason 是判活结论，也是回调被丢弃的原因；
// 它把“页面销毁”和“页面重建”两类失效严格区分开。
type Reason int

const (
	// ReasonOK 判活通过，回调可以执行。
	ReasonOK Reason = iota
	// ReasonDestroyed 令牌属于当前代，但当前代页面已销毁。
	ReasonDestroyed
	// ReasonStale 令牌属于旧代：页面已经重建，旧回调必须丢弃且不补发。
	ReasonStale
	// ReasonUnknown 令牌未登记、已结算过，或代次无法对应。
	ReasonUnknown
)

// String 便于日志与统计。
func (r Reason) String() string {
	switch r {
	case ReasonOK:
		return "ok"
	case ReasonDestroyed:
		return "destroyed"
	case ReasonStale:
		return "stale-recreated"
	case ReasonUnknown:
		return "unknown"
	default:
		return "unknown"
	}
}

// Token 是一次登记的判活令牌，随异步任务的完成回调一起传递。
// 调用方只能持有与传递，不能构造；判活器据此识别代次与登记项。
type Token struct {
	id    uint64
	epoch int64
}

// ID 返回登记编号（在同一 Guard 内单调递增）。
func (t Token) ID() uint64 { return t.id }

// Epoch 返回令牌签发时的页面代次。
func (t Token) Epoch() int64 { return t.epoch }

// TaskInfo 是“必须判活的回调集合”中的一项快照。
type TaskInfo struct {
	ID    uint64 // 登记编号
	Epoch int64  // 所属页面代次
	Kind  string // 任务标识，如 "bridge:vibrate"、"perm:mic"
}

// Stats 是判活统计，对应排查时对“销毁前后两类回调”的计数。
type Stats struct {
	// Registered 累计登记的异步任务回调数。
	Registered int64
	// Executed 判活通过、回调体实际执行的次数（销毁前正常触达）。
	Executed int64
	// Dropped 判活不通过而丢弃的总数。
	Dropped int64
	// DroppedDestroyed 因当前代页面已销毁而丢弃的数量。
	DroppedDestroyed int64
	// DroppedStale 因页面已重建、令牌属于旧代而丢弃的数量。
	DroppedStale int64
	// DroppedUnknown 因令牌无效或重复结算而丢弃的数量。
	DroppedUnknown int64
}

// DropRecord 记录一次丢弃的元数据。注意其中不包含回调体——
// 丢弃的回调永远没有被补发/重放的可能。
type DropRecord struct {
	At     time.Time
	Kind   string
	Epoch  int64
	Reason Reason
}

// dropLogCap 是丢弃记录环形缓冲的上限，只保留最近若干条供排查。
const dropLogCap = 128

// task 是必须判活集合中的一个未结算登记。
type task struct {
	id    uint64
	epoch int64
	kind  string
}

// Guard 是页面槽位的判活器，维护当前代次、阶段与必须判活的回调集合。
//
// 两种宿主形态都支持：
//
//   - 每页一个 Guard：页面销毁时调用 Destroy 后弃用该 Guard；
//     迟到回调按 ReasonDestroyed 丢弃。重建即新建 Device/Guard，
//     旧 Guard 上的回调自然全部判死。
//   - 桥接对象跨页面重建复用：重建时调用 Recreate 开启新一代，
//     旧代回调按 ReasonStale 丢弃；新代回调不受影响。
//
// Guard 零值不可用，请用 New 构造。
type Guard struct {
	mu     sync.Mutex
	epoch  int64
	phase  Phase
	nextID uint64
	tasks  map[uint64]*task
	stats  Stats
	drops  []DropRecord
}

// New 创建一个第一代、处于 PhaseActive 的判活器。
func New() *Guard {
	return &Guard{
		epoch: epochOne,
		phase: PhaseActive,
		tasks: make(map[uint64]*task),
	}
}

const epochOne int64 = 1

// Epoch 返回当前页面代次（从 1 开始，每次 Recreate 加 1）。
func (g *Guard) Epoch() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.epoch
}

// Phase 返回当前代页面所处阶段。
func (g *Guard) Phase() Phase {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.phase
}

// Register 登记一个“页面销毁后仍可能完成”的异步任务回调，返回判活令牌。
// 登记项进入必须判活集合，直到该回调经 Fire 结算后移出。
// kind 是可读任务标识，仅用于集合快照、丢弃日志与统计。
func (g *Guard) Register(kind string) Token {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.nextID++
	id := g.nextID
	g.tasks[id] = &task{id: id, epoch: g.epoch, kind: kind}
	g.stats.Registered++
	return Token{id: id, epoch: g.epoch}
}

// Outstanding 返回尚未结算的登记数。
//
// 它就是“必须判活的回调集合”的基数，等价于页面销毁时刻仍可能完成的
// 异步任务数：每个登记对应一个在途任务及其完成回调。
func (g *Guard) Outstanding() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.tasks)
}

// Snapshot 返回必须判活集合的快照，按登记编号升序，用于定出集合内容与排查。
func (g *Guard) Snapshot() []TaskInfo {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]TaskInfo, 0, len(g.tasks))
	for _, t := range g.tasks {
		out = append(out, TaskInfo{ID: t.id, Epoch: t.epoch, Kind: t.kind})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Check 只判活、不结算：返回令牌此刻是否允许触达界面以及原因。
// 大多数调用方应直接用 Fire；Check 适用于需要先判断再自行调度的场景。
func (g *Guard) Check(t Token) (bool, Reason) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.verdictLocked(t)
}

// verdictLocked 给出判活结论，调用时必须持有 g.mu。
func (g *Guard) verdictLocked(t Token) (bool, Reason) {
	cur, ok := g.tasks[t.id]
	if !ok || cur.epoch != t.epoch {
		// 未登记或已结算（含重复回调）。
		return false, ReasonUnknown
	}
	switch {
	case t.epoch < g.epoch:
		// 令牌来自旧代：页面已经重建。
		return false, ReasonStale
	case t.epoch > g.epoch:
		// 不可能由本 Guard 签发的“未来代”令牌。
		return false, ReasonUnknown
	case g.phase == PhaseDestroyed:
		// 同一代页面已销毁。
		return false, ReasonDestroyed
	default:
		return true, ReasonOK
	}
}

// Fire 在异步任务完成时结算一次回调：判活通过则执行 fn 更新界面，
// 否则按原因丢弃并累计统计、记录日志。无论通过与否，登记项都会移出集合。
//
// fn 在判活锁之外执行；fn 为 nil 时仅完成判活与结算。
// 返回值表示 fn 是否被实际执行（即判活是否通过）。
func (g *Guard) Fire(t Token, fn func()) bool {
	g.mu.Lock()
	live, reason := g.verdictLocked(t)
	cur := g.tasks[t.id]
	delete(g.tasks, t.id)

	kind, epoch := "", t.epoch
	if cur != nil {
		kind, epoch = cur.kind, cur.epoch
	}
	if live {
		g.stats.Executed++
		g.mu.Unlock()
		if fn != nil {
			fn()
		}
		return true
	}
	switch reason {
	case ReasonDestroyed:
		g.stats.DroppedDestroyed++
	case ReasonStale:
		g.stats.DroppedStale++
	default:
		g.stats.DroppedUnknown++
	}
	g.stats.Dropped++
	g.recordDropLocked(DropRecord{At: time.Now(), Kind: kind, Epoch: epoch, Reason: reason})
	g.mu.Unlock()
	return false
}

// Wrap 是最常用的接入方式：登记一个 kind 对应的异步任务，返回“任务完成时调用”
// 的闭包。闭包被调用时自动判活，只有页面仍属当前存活代才执行 onLive
// （通常是刷新界面）；否则回调被丢弃。
//
// 典型用法：
//
//	done := g.Wrap("bridge:vibrate", func() { view.Show(reply.Payload) })
//	go func() {
//	    r := nativeVibrate() // 后台任务
//	    _ = r
//	    done()               // 任务完成，回到回调边界判活
//	}()
//
// 返回的闭包对同一登记只应调用一次（重复调用按 ReasonUnknown 丢弃）。
func (g *Guard) Wrap(kind string, onLive func()) func() {
	t := g.Register(kind)
	return func() { g.Fire(t, onLive) }
}

// Destroy 标记当前代页面已销毁（对应宿主 onDestroy / 视图回收）。幂等。
//
// 之后完成的当前代迟到回调按 ReasonDestroyed 丢弃；已登记但尚未完成的
// 任务仍保留在集合中，待各自完成时结算——这正是“销毁后仍可能完成的
// 异步任务”的观测窗口。
func (g *Guard) Destroy() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.phase = PhaseDestroyed
}

// Recreate 宣告页面重建（配置变更、进程恢复或用户重新进入页面）：
// 代次加一、新阶段为存活，并返回新代次。
//
// 旧代所有未结算令牌在之后完成时一律按 ReasonStale 丢弃；本方法不清空、
// 不转移旧登记，也不存在把旧回调补发给新页面的路径。
func (g *Guard) Recreate() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.epoch++
	g.phase = PhaseActive
	return g.epoch
}

// Stats 返回判活统计的副本。
func (g *Guard) Stats() Stats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

// Drops 返回最近的丢弃记录副本（ oldest first，最多 dropLogCap 条）。
func (g *Guard) Drops() []DropRecord {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]DropRecord, len(g.drops))
	copy(out, g.drops)
	return out
}

func (g *Guard) recordDropLocked(r DropRecord) {
	g.drops = append(g.drops, r)
	if len(g.drops) > dropLogCap {
		g.drops = g.drops[len(g.drops)-dropLogCap:]
	}
}
