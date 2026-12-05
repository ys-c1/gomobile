// Package notify 管通知排程：免打扰时段拦截、每分钟速率上限。
// 实际发出的通知会刷新界面角标/通知栏，经主线程普通队列派发；
// 通知逐条有意义，不能合并，因此不用 PostCoalesce。
package notify

import (
	"sync"
	"time"

	"gomobile/internal/model"
	"gomobile/internal/thread"
)

// Item 是一条待发通知。
type Item struct {
	Title string
	At    time.Time
}

// Scheduler 管排程。
type Scheduler struct {
	mu     sync.Mutex
	perMin int
	quiet  [2]int // 免打扰起止小时，左闭右开；起止相等表示没有免打扰
	sent   []time.Time
	queue  []Item
	dp     thread.Dispatcher
}

// New 建排程器；dp 为 nil 时回退为调用线程直接执行（仅用于无界面环境）。
func New(perMin int, quietFrom, quietTo int, dp thread.Dispatcher) (*Scheduler, error) {
	if perMin <= 0 || perMin > 600 {
		return nil, model.ErrBadOption
	}
	if quietFrom < 0 || quietFrom > 23 || quietTo < 0 || quietTo > 23 {
		return nil, model.ErrBadOption
	}
	if dp == nil {
		dp = thread.Direct{}
	}
	return &Scheduler{perMin: perMin, quiet: [2]int{quietFrom, quietTo}, dp: dp}, nil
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
func (s *Scheduler) Enqueue(it Item, now time.Time) error {
	if s.inQuiet(now) {
		return model.ErrQuiet
	}
	s.mu.Lock()
	s.queue = append(s.queue, it)
	s.mu.Unlock()
	return nil
}

// Drain 在速率上限内取出发送，返回实际发出的条数。
// onSent 可为 nil；非空时每条发出的通知都在主线程回调一次（不合并）。
// 派发失败（主线程队列关闭/满）的通知不计数，回退到队头留待下次重试。
func (s *Scheduler) Drain(now time.Time, onSent func(Item)) int {
	s.mu.Lock()
	cut := now.Add(-time.Minute)
	kept := s.sent[:0]
	for _, t := range s.sent {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	s.sent = kept
	sent := 0
	for len(s.sent) < s.perMin && len(s.queue) > 0 {
		it := s.queue[0]
		s.queue = s.queue[1:]
		if onSent != nil {
			s.mu.Unlock()
			err := s.dp.Post(func() { onSent(it) })
			s.mu.Lock()
			if err != nil {
				// 未派发成功：退回队头，后续条目本轮不再处理。
				s.queue = append([]Item{it}, s.queue...)
				break
			}
		}
		s.sent = append(s.sent, now)
		sent++
	}
	s.mu.Unlock()
	return sent
}

// Len 返回排队数。
func (s *Scheduler) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.queue)
}
