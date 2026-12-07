package readsync

import (
	"sync"
	"time"
)

// OpState 是一条补传操作在 outbox 里的状态。
type OpState int

const (
	// OpPending 已在本机生效、等待首次上传。
	OpPending OpState = iota
	// OpSending 已交给传输层，等待 Ack。
	OpSending
	// OpFailed 上传失败，记录退避时间，可由自动补传或用户手动重试。
	OpFailed
	// OpSent 服务端已确认（或被 LWW 判定为旧状态但已对账）。
	OpSent
)

// String 便于日志与报表。
func (s OpState) String() string {
	switch s {
	case OpPending:
		return "pending"
	case OpSending:
		return "sending"
	case OpFailed:
		return "failed"
	case OpSent:
		return "sent"
	}
	return "unknown"
}

// OutboxItem 是 outbox 中的一条已读补传操作。
type OutboxItem struct {
	Receipt       Receipt `json:"receipt"`
	State         OpState `json:"state"`
	Attempts      int     `json:"attempts"`
	LastError     string  `json:"last_error,omitempty"`
	CreatedAtMS   int64   `json:"created_at_ms"`
	UpdatedAtMS   int64   `json:"updated_at_ms"`
	NextRetryAtMS int64   `json:"next_retry_at_ms,omitempty"`
}

// Outbox 是本机已读操作的补传队列：按 OpID 去重，保留重试次数与退避时刻。
//
// 与 internal/offline.Queue 的区别：这里是“至少一次 + 可重试”语义，
// Drain 出队后失败要能回到队列；同一条 OpID 的重试在服务端幂等。
type Outbox struct {
	mu    sync.Mutex
	items map[string]*OutboxItem
	order []string
}

// NewOutbox 建空 outbox。
func NewOutbox() *Outbox {
	return &Outbox{items: map[string]*OutboxItem{}}
}

// Add 入队一条已读操作；OpID 重复返回 false（重复点击/重复入队被挡住）。
func (o *Outbox) Add(r Receipt, nowMS int64) bool {
	if r.OpID == "" {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, ok := o.items[r.OpID]; ok {
		return false
	}
	o.items[r.OpID] = &OutboxItem{
		Receipt:     r,
		State:       OpPending,
		CreatedAtMS: nowMS,
		UpdatedAtMS: nowMS,
	}
	o.order = append(o.order, r.OpID)
	return true
}

// Get 按 OpID 取条目副本。
func (o *Outbox) Get(opID string) (OutboxItem, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	it, ok := o.items[opID]
	if !ok {
		return OutboxItem{}, false
	}
	return *it, true
}

// Pending 返回当前需要上传的条目（按入队顺序）。
//
// force=true（用户手动重试 / 一次完整 SyncOnce）时忽略退避时刻，全部取出；
// force=false（后台自动补传）时只取 Pending 或退避时刻已到的 Failed。
// 取出的条目标记为 OpSending。
func (o *Outbox) Pending(nowMS int64, limit int, force bool) []OutboxItem {
	o.mu.Lock()
	defer o.mu.Unlock()
	var out []OutboxItem
	for _, id := range o.order {
		it := o.items[id]
		if it.State == OpSent || it.State == OpSending {
			continue
		}
		if it.State == OpFailed && !force && it.NextRetryAtMS > nowMS {
			continue
		}
		if limit > 0 && len(out) >= limit {
			break
		}
		it.State = OpSending
		it.UpdatedAtMS = nowMS
		out = append(out, *it)
	}
	return out
}

// MarkSent 把一批 OpID 标记为已确认。
func (o *Outbox) MarkSent(ids []string, nowMS int64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, id := range ids {
		if it, ok := o.items[id]; ok {
			it.State = OpSent
			it.LastError = ""
			it.NextRetryAtMS = 0
			it.UpdatedAtMS = nowMS
		}
	}
}

// MarkFailed 记录一次失败并按指数退避安排下次自动重试时刻。
func (o *Outbox) MarkFailed(id string, nowMS int64, err error, backoff time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	it, ok := o.items[id]
	if !ok {
		return
	}
	it.Attempts++
	it.State = OpFailed
	it.UpdatedAtMS = nowMS
	if err != nil {
		it.LastError = err.Error()
	}
	if backoff > 0 {
		it.NextRetryAtMS = nowMS + backoff.Milliseconds()
	}
}

// PendingCount 返回尚未确认（含发送中/失败/待发）的操作数。
func (o *Outbox) PendingCount() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := 0
	for _, it := range o.items {
		if it.State != OpSent {
			n++
		}
	}
	return n
}

// Len 返回队列条目总数（含已确认）。
func (o *Outbox) Len() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.order)
}

// Snapshot 返回全部条目的有序副本。
func (o *Outbox) Snapshot() []OutboxItem {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]OutboxItem, 0, len(o.order))
	for _, id := range o.order {
		out = append(out, *o.items[id])
	}
	return out
}

// Backoff 计算第 attempt 次失败后的退避时长：base * 2^attempt，封顶 max。
// attempt 从 1 开始（第一次失败后）。
func Backoff(attempt int, base, max time.Duration) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	d := base << (attempt - 1) // base, 2*base, 4*base ...
	if d <= 0 || d > max {
		return max
	}
	return d
}
