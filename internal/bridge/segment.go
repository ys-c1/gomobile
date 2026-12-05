// 号段与回收窗口：请求号从定长号段里取，取走的号在回收窗口过后才能再发。
package bridge

import (
	"fmt"
	"sync"
	"time"

	"gomobile/internal/model"
)

// Window 是回收窗口的可行区间。
//
// 下界由最大往返时延差决定：同一个批次里，最快完成的请求先释放号，而最慢的请求
// 仍在路上；两者到达时刻最多相差 RTMax−RTMin。号若在此差之前就回收重发，迟到的
// 回包会被配给新请求（错配）或无主可归。故 W ≥ RTMax−RTMin。
//
// 上界由号段容量除以峰值速率决定：峰值下每秒要发 PeakRate 个请求，而每个号在
// 回收窗口内被占住，窗口占用的号数约为 PeakRate·W；号段只有 Capacity 个号，
// 故 Capacity ≥ PeakRate·W，即 W ≤ Capacity/PeakRate。
type Window struct {
	Capacity int           // 号段容量
	PeakRate float64       // 峰值请求速率，个/秒
	RTMin    time.Duration // 最短往返时延
	RTMax    time.Duration // 最长往返时延
}

// Lower 是窗口下界：最大往返时延差。
func (w Window) Lower() time.Duration {
	if w.RTMax <= w.RTMin {
		return 0
	}
	return w.RTMax - w.RTMin
}

// Upper 是窗口上界：号段容量除以峰值速率。
func (w Window) Upper() (time.Duration, bool) {
	if w.Capacity <= 0 || w.PeakRate <= 0 {
		return 0, false
	}
	return time.Duration(float64(w.Capacity) / w.PeakRate * float64(time.Second)), true
}

// Feasible 返回窗口是否非空；空区间表示两个方向的要求互相冲突。
func (w Window) Feasible() bool {
	hi, ok := w.Upper()
	return ok && w.Lower() <= hi
}

// Clamp 给出落在可行区间内的窗口；区间为空时返回 false。
func (w Window) Clamp() (time.Duration, bool) {
	if !w.Feasible() {
		return 0, false
	}
	hi, _ := w.Upper()
	lo := w.Lower()
	if lo > 0 && lo <= hi {
		return lo, true
	}
	return hi, true
}

// slot 是号段里的一个号。
type slot struct {
	issued   bool      // 是否发出过
	inFlight bool      // 当前是否在某次在途请求手里
	holder   int64     // 当前持有者的请求序号，用于识别错配
	freeAt   time.Time // 回收窗口到期时刻
}

// Segment 是定长号段。请求号取自号段，回收窗口过后才可重发。
type Segment struct {
	mu     sync.Mutex
	cap    int
	window time.Duration
	slots  []slot
	next   int
	serial int64
}

// NewSegment 建号段。capacity<=0 表示不设上限；window<=0 表示立即回收。
func NewSegment(capacity int, window time.Duration) *Segment {
	if capacity < 0 {
		capacity = 0
	}
	if window < 0 {
		window = 0
	}
	s := &Segment{cap: capacity, window: window}
	if capacity > 0 {
		s.slots = make([]slot, capacity)
	}
	return s
}

// Bounded 返回是否为定长号段。
func (s *Segment) Bounded() bool { return s.cap > 0 }

// Begin 发一个号。定长号段无号可用时返回 ErrExhausted。
func (s *Segment) Begin(now time.Time) (id string, serial int64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx, ok := s.pick(now)
	if !ok {
		return "", 0, model.ErrExhausted
	}
	s.serial++
	sl := &s.slots[idx]
	sl.issued = true
	sl.inFlight = true
	sl.holder = s.serial
	return fmt.Sprintf("m%d", idx), s.serial, nil
}

// pick 找一个空闲的号：未发出过的，或窗口已到期的。调用方持锁。
func (s *Segment) pick(now time.Time) (int, bool) {
	if s.cap == 0 {
		idx := s.next
		s.next++
		for idx >= len(s.slots) {
			s.slots = append(s.slots, slot{})
		}
		return idx, true
	}
	for i := 0; i < s.cap; i++ {
		idx := (s.next + i) % s.cap
		sl := &s.slots[idx]
		if !sl.issued || (!sl.inFlight && !now.Before(sl.freeAt)) {
			s.next = (idx + 1) % s.cap
			return idx, true
		}
	}
	return 0, false
}

// Release 结算一个号：该号进入回收窗口，到期前不可重发。
func (s *Segment) Release(id string, serial int64, now time.Time) bool {
	idx, ok := parseID(id)
	if !ok {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if idx >= len(s.slots) {
		return false
	}
	sl := &s.slots[idx]
	if !sl.inFlight || sl.holder != serial {
		return false
	}
	sl.inFlight = false
	sl.freeAt = now.Add(s.window)
	return true
}

// Deliver 按号配对回包，并让该号从 now 起进入回收窗口。
// 号不在当前在途集合里（迟到的、已回收的）返回 false。
// 返回配到的请求序号，供调用方核对是否张冠李戴。
func (s *Segment) Deliver(id string, now time.Time) (serial int64, ok bool) {
	idx, parsed := parseID(id)
	if !parsed {
		return 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if idx >= len(s.slots) {
		return 0, false
	}
	sl := &s.slots[idx]
	if !sl.inFlight {
		return 0, false
	}
	serial = sl.holder
	sl.inFlight = false
	sl.freeAt = now.Add(s.window)
	return serial, true
}

// InFlight 返回在途（尚未结算）的号数。
func (s *Segment) InFlight() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for i := range s.slots {
		if s.slots[i].inFlight {
			n++
		}
	}
	return n
}

// Held 返回正被占用（在途或回收窗口未到期）的号数。
func (s *Segment) Held(now time.Time) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for i := range s.slots {
		sl := &s.slots[i]
		if !sl.issued {
			continue
		}
		if sl.inFlight || now.Before(sl.freeAt) {
			n++
		}
	}
	return n
}

func parseID(id string) (int, bool) {
	var idx int
	if _, err := fmt.Sscanf(id, "m%d", &idx); err != nil {
		return 0, false
	}
	return idx, true
}
