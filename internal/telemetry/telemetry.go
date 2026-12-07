// Package telemetry 做通知送达链路的异步埋点与归因核算。
//
// 一条通知从入队到点击要跨多个环节，每个环节都带同一个消息号（MsgID）。
// 任何一段缺失，后一段就无法归因到具体消息；事件先进入有界缓冲，由后台
// 协程聚合，发送侧只做一次非阻塞投递，不参与锁与落盘。
package telemetry

import (
	"sync"
	"sync/atomic"
)

// Stage 是埋点环节，按链路顺序排列。
type Stage uint8

const (
	// Enqueued 客户端已受理并排入待发队列。用于算排队耗时，不是送达证明的必需段。
	Enqueued Stage = iota
	// Dispatched 已交给系统推送通道，事件里带第几次尝试（Attempt）。
	Dispatched
	// Delivered 设备侧确认到达。必须与 Dispatched 用同一 MsgID 对上。
	Delivered
	// Clicked 用户点击，点击落地页需透传同一个 MsgID。
	Clicked
	// Failed 本次发送尝试失败；重试仍沿用同一 MsgID，只递增 Attempt。
	Failed
)

// 送达证明与归因所需的最小段集合。缺任意一段即断链。
var (
	RequiredDeliveryStages    = []Stage{Dispatched, Delivered}
	RequiredAttributionStages = []Stage{Dispatched, Delivered, Clicked}
)

// Segments 是一条消息已上报的段事件。
type Segments map[Stage]Event

// Missing 返回链路里缺的必需段；needed 为空时用 RequiredDeliveryStages。
// 返回空切片表示能完整证明送达（或完整归因）。
func (evs Segments) Missing(needed []Stage) []Stage {
	if needed == nil {
		needed = RequiredDeliveryStages
	}
	var miss []Stage
	for _, s := range needed {
		if _, ok := evs[s]; !ok {
			miss = append(miss, s)
		}
	}
	return miss
}

// String 便于日志与报表。
func (s Stage) String() string {
	switch s {
	case Enqueued:
		return "enqueued"
	case Dispatched:
		return "dispatched"
	case Delivered:
		return "delivered"
	case Clicked:
		return "clicked"
	case Failed:
		return "failed"
	}
	return "unknown"
}

func (s Stage) valid() bool { return s <= Failed }

// Event 是一条埋点事件。MsgID 是跨段关联键，重试不得换号。
type Event struct {
	MsgID   string
	Stage   Stage
	AtMS    int64
	Attempt int // 第几次发送尝试，从 1 开始；非发送段填 1 即可
}

// DefaultBuffer 是异步缓冲区默认容量。
const DefaultBuffer = 512

// chain 是单条消息的链路状态。只保留各段最早的一条，避免重试把时间线推后。
type chain struct {
	seg      map[Stage]Event
	attempts int // 观察到的最大尝试序号
}

// Recorder 是有界缓冲 + 单后台协程的聚合器。
//
// Record 只做一次非阻塞 channel 投递：缓冲满即丢弃并计数，绝不阻塞发送。
// Snapshot 拿到的是已经聚合完的链路视图；需要确定性结果时先 Flush。
type Recorder struct {
	in    chan Event
	flush chan chan struct{}
	stop  chan struct{}
	done  chan struct{}

	closed    atomic.Bool
	closeOnce sync.Once
	dropped   atomic.Int64
	rejected  atomic.Int64

	mu         sync.Mutex
	chains     map[string]*chain
	events     int
	duplicates int
}

// New 建一个异步聚合器并启动后台协程。capacity 小于等于 0 时用 DefaultBuffer。
func New(capacity int) *Recorder {
	if capacity <= 0 {
		capacity = DefaultBuffer
	}
	r := &Recorder{
		in:     make(chan Event, capacity),
		flush:  make(chan chan struct{}),
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
		chains: map[string]*chain{},
	}
	go r.loop()
	return r
}

// Record 非阻塞投递一条事件。返回 false 表示消息号非法、已关闭或缓冲已满。
func (r *Recorder) Record(ev Event) bool {
	if r == nil {
		return false
	}
	if ev.MsgID == "" || !ev.Stage.valid() {
		r.rejected.Add(1)
		return false
	}
	if r.closed.Load() {
		r.rejected.Add(1)
		return false
	}
	if ev.Attempt <= 0 {
		ev.Attempt = 1
	}
	select {
	case r.in <- ev:
		return true
	default:
		r.dropped.Add(1)
		return false
	}
}

func (r *Recorder) loop() {
	defer close(r.done)
	for {
		select {
		case ev := <-r.in:
			r.apply(ev)
		case ack := <-r.flush:
			r.drain()
			close(ack)
		case <-r.stop:
			r.drain()
			return
		}
	}
}

func (r *Recorder) drain() {
	for {
		select {
		case ev := <-r.in:
			r.apply(ev)
		default:
			return
		}
	}
}

func (r *Recorder) apply(ev Event) {
	r.mu.Lock()
	defer r.mu.Unlock()

	c := r.chains[ev.MsgID]
	if c == nil {
		c = &chain{seg: map[Stage]Event{}}
		r.chains[ev.MsgID] = c
	}
	if ev.Attempt > c.attempts {
		c.attempts = ev.Attempt
	}
	if prev, ok := c.seg[ev.Stage]; ok {
		// 同一消息同一环节再次上报：重试或重复回调，只记一次上报量。
		r.duplicates++
		_ = prev
		return
	}
	c.seg[ev.Stage] = ev
	r.events++
}

// Flush 等后台协程处理完当前已投递的事件。已关闭时立即返回。
func (r *Recorder) Flush() {
	if r == nil || r.closed.Load() {
		return
	}
	ack := make(chan struct{})
	select {
	case r.flush <- ack:
		select {
		case <-ack:
		case <-r.done:
		}
	case <-r.done:
	}
}

// Close 停止接收，排空缓冲后退出后台协程。可重复调用。
func (r *Recorder) Close() {
	if r == nil {
		return
	}
	r.closeOnce.Do(func() {
		r.closed.Store(true)
		close(r.stop)
		<-r.done
	})
}

// Report 是一次快照的聚合结果。
type Report struct {
	UniqueMsgs int // 出现过的消息号数
	Inbound    int // 有到达或点击证据的消息数（归因分母）
	Enqueued   int
	Dispatched int
	Delivered  int
	Clicked    int
	Failed     int

	DeliveryComplete int // 发送 + 到达
	ChainComplete    int // 发送 + 到达 + 点击
	Broken           int // 有后段但缺前序必需段的消息数
	Orphan           int // 有到达/点击但没有发送记录：无法归因

	Events     int // 去重后的段事件数，即上报量
	Duplicates int // 被重试/重复回调压掉的事件数
	Dropped    int // 缓冲满丢弃
	Rejected   int // 消息号非法或已关闭

	Attempts int // 各消息最大尝试序号之和：逻辑发送次数
	Retried  int // 发生过重试的消息数
}

// Snapshot 返回当前聚合快照。不会阻塞发送侧。
func (r *Recorder) Snapshot() Report {
	if r == nil {
		return Report{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	rep := Report{
		UniqueMsgs: len(r.chains),
		Events:     r.events,
		Duplicates: r.duplicates,
		Dropped:    int(r.dropped.Load()),
		Rejected:   int(r.rejected.Load()),
	}
	for _, c := range r.chains {
		_, hasEnq := c.seg[Enqueued]
		_, hasDsp := c.seg[Dispatched]
		_, hasDlv := c.seg[Delivered]
		_, hasClk := c.seg[Clicked]
		_, hasFail := c.seg[Failed]

		if hasEnq {
			rep.Enqueued++
		}
		if hasDsp {
			rep.Dispatched++
		}
		if hasDlv {
			rep.Delivered++
		}
		if hasClk {
			rep.Clicked++
		}
		if hasFail {
			rep.Failed++
		}
		if c.attempts > 0 {
			rep.Attempts += c.attempts
			if c.attempts > 1 {
				rep.Retried++
			}
		}

		if hasDlv || hasClk {
			rep.Inbound++
		}
		if !hasDsp && (hasDlv || hasClk) {
			rep.Orphan++
		}
		if hasDsp && hasDlv {
			rep.DeliveryComplete++
			if hasClk {
				rep.ChainComplete++
			}
		}
		if (hasDlv && !hasDsp) || (hasClk && !hasDlv) || (hasClk && !hasDsp) {
			rep.Broken++
		}
	}
	return rep
}

// AttributionCoverage 返回有到达/点击证据的消息中，能对上发送记录的比例。
func (r Report) AttributionCoverage() float64 {
	if r.Inbound == 0 {
		return 0
	}
	return float64(r.Inbound-r.Orphan) / float64(r.Inbound)
}

// DeliveryRate 返回发送过的消息中，完整走到到达的比例。
func (r Report) DeliveryRate() float64 {
	if r.Dispatched == 0 {
		return 0
	}
	return float64(r.DeliveryComplete) / float64(r.Dispatched)
}

// ClickRate 返回已到达消息中，完整走到点击的比例。
func (r Report) ClickRate() float64 {
	if r.DeliveryComplete == 0 {
		return 0
	}
	return float64(r.ChainComplete) / float64(r.DeliveryComplete)
}

// View 是对比两版埋点时的口径：只看有到达/点击证据的消息。
type View struct {
	Name    string
	Inbound int // 分母
	Matched int // 能对上发送记录的数量
	Events  int // 上报事件总量
}

// Coverage 返回归因覆盖率。
func (v View) Coverage() float64 {
	if v.Inbound == 0 {
		return 0
	}
	return float64(v.Matched) / float64(v.Inbound)
}

// Diff 是两版埋点的差值。
type Diff struct {
	BaselineCoverage float64 // 0..1
	FullCoverage     float64
	GainPP           float64 // 覆盖率提升的百分点
	ResidualGapPP    float64 // 补齐后仍无法归因的百分点
	EventDelta       int     // 上报量差值
	VolumeRatio      float64 // 补齐后 / 补齐前
}

// CompareVersions 对比“只埋点击”与“全链路”两版口径。
// 47% 这类历史结论应代入两版真实计数，而不是沿用旧口径的分母。
func CompareVersions(baseline, full View) Diff {
	d := Diff{
		BaselineCoverage: baseline.Coverage(),
		FullCoverage:     full.Coverage(),
		GainPP:           (full.Coverage() - baseline.Coverage()) * 100,
		ResidualGapPP:    (1 - full.Coverage()) * 100,
		EventDelta:       full.Events - baseline.Events,
	}
	if baseline.Events > 0 {
		d.VolumeRatio = float64(full.Events) / float64(baseline.Events)
	}
	return d
}

// ViewFromReport 把快照转成对比口径。
func ViewFromReport(name string, r Report) View {
	return View{Name: name, Inbound: r.Inbound, Matched: r.Inbound - r.Orphan, Events: r.Events}
}

// UnattributedRate 返回有到达/点击证据的消息中无法归因的占比。
func (r Report) UnattributedRate() float64 {
	if r.Inbound == 0 {
		return 0
	}
	return float64(r.Orphan) / float64(r.Inbound)
}
