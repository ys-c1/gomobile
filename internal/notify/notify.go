// Package notify 管通知排程：免打扰时段分级拦截、穿透上限与审计、每分钟速率上限。
package notify

import (
	"sync"
	"time"

	"gomobile/internal/model"
)

// Level 是通知等级。
type Level int

const (
	Normal   Level = iota // 普通：静默时段一律拦截
	Critical              // 关键：命中穿透白名单且在当夜次数上限内可放行
)

// Item 是一条待发通知。
type Item struct {
	Kind  string // 事件种类，穿透白名单按它匹配
	Title string
	Level Level
	At    time.Time
}

// AuditEntry 是一次穿透裁决，谁放的、为什么，事后可查。
type AuditEntry struct {
	At      time.Time
	Kind    string
	Title   string
	Allowed bool
	Reason  string // 裁决原因：白名单放行 / 等级不足 / 不在白名单 / 当夜穿透次数用完
	Left    int    // 裁决后当夜剩余穿透次数
}

// Scheduler 管排程。
type Scheduler struct {
	mu          sync.Mutex
	perMin      int
	quiet       [2]int // 免打扰起止小时，左闭右开；起止相等表示没有免打扰
	pierceKinds map[string]bool
	pierceCap   int // 每夜穿透上限；0 表示全静默
	pierceUsed  int
	nightKey    string // 当前静默夜的标识，跨夜重置计数
	sent        []time.Time
	queue       []Item
	audit       []AuditEntry
}

// New 建排程器。pierceKinds 是允许穿透静默的事件种类，pierceCap 是每夜穿透上限。
func New(perMin int, quietFrom, quietTo int, pierceKinds []string, pierceCap int) (*Scheduler, error) {
	if perMin <= 0 || perMin > 600 {
		return nil, model.ErrBadOption
	}
	if quietFrom < 0 || quietFrom > 23 || quietTo < 0 || quietTo > 23 {
		return nil, model.ErrBadOption
	}
	if pierceCap < 0 || pierceCap > 50 {
		return nil, model.ErrBadOption
	}
	kinds := make(map[string]bool, len(pierceKinds))
	for _, k := range pierceKinds {
		if k == "" {
			return nil, model.ErrBadOption
		}
		kinds[k] = true
	}
	return &Scheduler{perMin: perMin, quiet: [2]int{quietFrom, quietTo},
		pierceKinds: kinds, pierceCap: pierceCap}, nil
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

// windowStart 返回 t 所在静默时段的起点，用于按夜重置穿透计数。
func (s *Scheduler) windowStart(t time.Time) time.Time {
	from, to := s.quiet[0], s.quiet[1]
	start := time.Date(t.Year(), t.Month(), t.Day(), from, 0, 0, 0, t.Location())
	if from > to && t.Hour() < to {
		start = start.AddDate(0, 0, -1)
	}
	return start
}

// Enqueue 入队；处于免打扰时段走穿透裁决。
func (s *Scheduler) Enqueue(it Item, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inQuiet(now) {
		return s.pierce(it, now)
	}
	s.queue = append(s.queue, it)
	return nil
}

// pierce 裁决静默时段是否放行，无论放行与否都记审计。调用方须持锁。
func (s *Scheduler) pierce(it Item, now time.Time) error {
	key := s.windowStart(now).Format("2006-01-02T15")
	if key != s.nightKey {
		s.nightKey = key
		s.pierceUsed = 0
	}
	entry := AuditEntry{At: now, Kind: it.Kind, Title: it.Title}
	var err error
	switch {
	case it.Level != Critical:
		entry.Reason = "等级不足"
		err = model.ErrQuiet
	case !s.pierceKinds[it.Kind]:
		entry.Reason = "不在白名单"
		err = model.ErrQuiet
	case s.pierceUsed >= s.pierceCap:
		entry.Reason = "当夜穿透次数用完"
		err = model.ErrPierceCap
	default:
		s.pierceUsed++
		s.queue = append(s.queue, it)
		entry.Allowed = true
		entry.Reason = "白名单放行"
	}
	entry.Left = s.pierceCap - s.pierceUsed
	s.audit = append(s.audit, entry)
	return err
}

// Audit 返回穿透裁决日志的副本，只增不删。
func (s *Scheduler) Audit() []AuditEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]AuditEntry, len(s.audit))
	copy(out, s.audit)
	return out
}

// PierceLeft 返回 now 所在静默夜的剩余穿透次数；非静默时段返回满额。
func (s *Scheduler) PierceLeft(now time.Time) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.inQuiet(now) {
		return s.pierceCap
	}
	if s.windowStart(now).Format("2006-01-02T15") != s.nightKey {
		return s.pierceCap
	}
	return s.pierceCap - s.pierceUsed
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
