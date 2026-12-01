// Package notify 管通知排程：免打扰时段拦截、每分钟速率上限。
package notify

import (
	"sync"
	"time"

	"gomobile/internal/model"
)

// Item 是一条待发通知。
type Item struct {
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
}

// New 建排程器。
func New(perMin int, quietFrom, quietTo int) (*Scheduler, error) {
	if perMin <= 0 || perMin > 600 {
		return nil, model.ErrBadOption
	}
	if quietFrom < 0 || quietFrom > 23 || quietTo < 0 || quietTo > 23 {
		return nil, model.ErrBadOption
	}
	return &Scheduler{perMin: perMin, quiet: [2]int{quietFrom, quietTo}}, nil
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
func (s *Scheduler) Drain(now time.Time) int {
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
		return 0
	}
	sent := 0
	for sent < room && len(s.queue) > 0 {
		s.queue = s.queue[1:]
		s.sent = append(s.sent, now)
		sent++
	}
	return sent
}

// Len 返回排队数。
func (s *Scheduler) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.queue)
}
