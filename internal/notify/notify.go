// Package notify 管通知排程：免打扰时段拦截、每分钟速率上限。
package notify

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"gomobile/internal/model"
	"gomobile/internal/telemetry"
)

// Item 是一条待发通知。ID 是消息号，发送、到达、点击都用它关联。
type Item struct {
	ID    string
	Title string
	At    time.Time
}

// Scheduler 管排程。
type Scheduler struct {
	mu       sync.Mutex
	perMin   int
	quiet    [2]int // 免打扰起止小时，左闭右开；起止相等表示没有免打扰
	sent     []time.Time
	queue    []Item
	attempts map[string]int  // 消息号 -> 已尝试次数，重试不换号
	known    map[string]bool // 已入过队的消息号，防止重复入队
	queued   map[string]bool // 当前仍在待发队列里的消息号
	seq      int64
	tel      *telemetry.Recorder
}

// SetRecorder 挂上异步埋点器；不挂也能照常发送。
func (s *Scheduler) SetRecorder(r *telemetry.Recorder) {
	s.mu.Lock()
	s.tel = r
	s.mu.Unlock()
}

// NextID 生成消息号，重试时沿用同一个。
func (s *Scheduler) NextID() string {
	n := atomic.AddInt64(&s.seq, 1)
	return fmt.Sprintf("n%d", n)
}

// New 建排程器。
func New(perMin int, quietFrom, quietTo int) (*Scheduler, error) {
	if perMin <= 0 || perMin > 600 {
		return nil, model.ErrBadOption
	}
	if quietFrom < 0 || quietFrom > 23 || quietTo < 0 || quietTo > 23 {
		return nil, model.ErrBadOption
	}
	return &Scheduler{perMin: perMin, quiet: [2]int{quietFrom, quietTo},
		attempts: map[string]int{}, known: map[string]bool{}, queued: map[string]bool{}}, nil
}

func (s *Scheduler) inQuiet(t time.Time) bool {
	from, to := s.quiet[0], s.quiet[1]
	if from == to {
		return false
	}
	h := t.Hour()
	if from < to {
		return h >= from && h < to
	}
	return h >= from || h < to
}

// Enqueue 入队；处于免打扰时段直接拒绝。
// 同一消息号不能重复入队：重试必须走 Retry，否则一条会被记两次。
// 埋点只是缓冲投递，失败不影响入队结果；缓冲满时丢的是埋点，不是通知。
func (s *Scheduler) Enqueue(it Item, now time.Time) error {
	return s.enqueue(it, now, false)
}

// maxAttempts 是一条通知允许的最大发送尝试次数。
const maxAttempts = 5

// Retry 用原消息号重新入队，尝试序号由 Drain 递增。It.ID 必须与首次相同。
func (s *Scheduler) Retry(it Item, now time.Time) error {
	if it.ID == "" {
		return model.ErrBadOption
	}
	return s.enqueue(it, now, true)
}

func (s *Scheduler) enqueue(it Item, now time.Time, retry bool) error {
	if s.inQuiet(now) {
		return model.ErrQuiet
	}
	if it.ID == "" {
		it.ID = s.NextID()
	}
	s.mu.Lock()
	if retry {
		if s.queued[it.ID] {
			s.mu.Unlock()
			return model.ErrDuplicate // 已经在队里，重试会造成一次发送记两次
		}
		if s.attempts[it.ID] == 0 {
			s.mu.Unlock()
			return model.ErrBadOption // 没有首次发送记录，不是重试
		}
		if s.attempts[it.ID] >= maxAttempts {
			s.mu.Unlock()
			return model.ErrBadOption // 超过重试上限
		}
	} else if s.known[it.ID] {
		s.mu.Unlock()
		return model.ErrDuplicate
	}
	s.known[it.ID] = true
	s.queued[it.ID] = true
	s.queue = append(s.queue, it)
	tel := s.tel
	s.mu.Unlock()
	if tel != nil {
		tel.Record(telemetry.Event{MsgID: it.ID, Stage: telemetry.Enqueued, AtMS: now.UnixMilli(), Attempt: 1})
	}
	return nil
}

// Sent 是一条实际发出的通知及其尝试序号。
type Sent struct {
	Item
	Attempt int
}

// Drain 在速率上限内取出发送，返回本批实际发出的条目（消息号不变）。
func (s *Scheduler) Drain(now time.Time) []Sent {
	s.mu.Lock()
	defer s.mu.Unlock()
	cut := now.Add(-time.Minute)
	kept := s.sent[:0]
	for _, t := range s.sent {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	s.sent = kept
	room := s.perMin - len(s.sent)
	if room <= 0 {
		return nil
	}
	var out []Sent
	for len(out) < room && len(s.queue) > 0 {
		it := s.queue[0]
		s.queue = s.queue[1:]
		delete(s.queued, it.ID)
		attempt := 1
		if prev, ok := s.attempts[it.ID]; ok {
			attempt = prev + 1
		}
		s.attempts[it.ID] = attempt
		s.sent = append(s.sent, now)
		out = append(out, Sent{Item: it, Attempt: attempt})
		if s.tel != nil {
			s.tel.Record(telemetry.Event{MsgID: it.ID, Stage: telemetry.Dispatched, AtMS: now.UnixMilli(), Attempt: attempt})
		}
	}
	return out
}

// MarkFailed 记录一次发送失败。重试请用 Retry 并沿用同一消息号。
func (s *Scheduler) MarkFailed(id string, now time.Time) {
	s.mu.Lock()
	tel := s.tel
	s.mu.Unlock()
	if tel != nil {
		tel.Record(telemetry.Event{MsgID: id, Stage: telemetry.Failed, AtMS: now.UnixMilli(), Attempt: s.attemptOf(id)})
	}
}

func (s *Scheduler) attemptOf(id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := s.attempts[id]; n > 0 {
		return n
	}
	return 1
}

// MarkDelivered 记录设备侧到达确认，必须用发送时的同一消息号。
func (s *Scheduler) MarkDelivered(id string, now time.Time) {
	s.mu.Lock()
	tel := s.tel
	s.mu.Unlock()
	if tel != nil {
		tel.Record(telemetry.Event{MsgID: id, Stage: telemetry.Delivered, AtMS: now.UnixMilli(), Attempt: s.attemptOf(id)})
	}
}

// MarkClicked 记录点击。深链落地页必须把同一个消息号透传回来。
func (s *Scheduler) MarkClicked(id string, now time.Time) {
	s.mu.Lock()
	tel := s.tel
	s.mu.Unlock()
	if tel != nil {
		tel.Record(telemetry.Event{MsgID: id, Stage: telemetry.Clicked, AtMS: now.UnixMilli(), Attempt: s.attemptOf(id)})
	}
}

// Len 返回排队数。
func (s *Scheduler) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.queue)
}
