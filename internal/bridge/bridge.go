// Package bridge 做请求-回包配对：按请求号配对，号段带回收窗口。
package bridge

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"gomobile/internal/model"
)

// Caller 维护在途请求。
//
// 配对按请求号做：回包带的是哪个号就配给哪个请求，与到达次序无关。通道只保证
// 送达不保证次序，按到达顺序配对在并发下会把甲的结果给乙；按号配对后错配为零。
//
// 号来自 Segment。定长号段必须回收号，而回收窗口决定迟到的回包有没有地方可去：
// 过早回收，迟到的回包会落到已重发的新请求上；过晚回收，峰值下号段被占满。
// 可行区间见 Window。
type Caller struct {
	mu      sync.Mutex
	seq     int64
	pending map[string]*entry
	timeout time.Duration
	seg     *Segment
	now     func() time.Time
}

type entry struct {
	ch     chan model.Reply
	serial int64
}

// New 建调用器：号段不设上限（号单调递增、不回收），仅保留超时与按号配对。
func New(timeout time.Duration) *Caller {
	return NewBounded(timeout, 0, 0)
}

// NewBounded 建带定长号段与回收窗口的调用器。
// capacity<=0 表示号段不设上限；window<=0 表示号立即回收。
func NewBounded(timeout time.Duration, capacity int, window time.Duration) *Caller {
	return &Caller{
		pending: map[string]*entry{},
		timeout: timeout,
		seg:     NewSegment(capacity, window),
		now:     time.Now,
	}
}

// NextID 生成递增 ID（兼容旧接口，不占用号段）。
func (c *Caller) NextID() string {
	n := atomic.AddInt64(&c.seq, 1)
	return fmt.Sprintf("m%d", n)
}

// Begin 从号段取一个号，登记一个在途请求并返回号与等待通道。
// 定长号段无号可用时返回 ErrExhausted 与非 nil 通道（通道不会被投递）。
func (c *Caller) Begin() (string, chan model.Reply) {
	id, ch, err := c.BeginE()
	if err != nil {
		return "", ch
	}
	return id, ch
}

// BeginE 同 Begin，额外返回取号错误。
func (c *Caller) BeginE() (string, chan model.Reply, error) {
	ch := make(chan model.Reply, 1)
	id, serial, err := c.seg.Begin(c.now())
	if err != nil {
		return "", ch, err
	}
	c.mu.Lock()
	c.pending[id] = &entry{ch: ch, serial: serial}
	c.mu.Unlock()
	return id, ch, nil
}

// Wait 等回包，超时返回错误并清理：注销登记并把号交回号段进入回收窗口。
func (c *Caller) Wait(id string, ch chan model.Reply) (model.Reply, error) {
	var serial int64
	defer func() {
		c.mu.Lock()
		e, ok := c.pending[id]
		if ok && e.ch == ch {
			serial = e.serial
			delete(c.pending, id)
		}
		c.mu.Unlock()
		if ok {
			c.seg.Release(id, serial, c.now())
		}
	}()
	select {
	case r := <-ch:
		return r, r.Err
	case <-time.After(c.timeout):
		return model.Reply{ID: id}, model.ErrTimeout
	}
}

// Deliver 按回包里的请求号投递，投递成功即把号结算进回收窗口。
// 号不在在途集合里（迟到的、号段已回收并重发的旧号）返回 false，回包就此丢弃，
// 绝不改配给别的请求。
func (c *Caller) Deliver(r model.Reply) bool {
	c.mu.Lock()
	e, ok := c.pending[r.ID]
	c.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case e.ch <- r:
		c.seg.Deliver(r.ID, c.now())
		return true
	default:
		return false
	}
}

// Inflight 返回在途数。
func (c *Caller) Inflight() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.pending)
}

// Segment 返回底层号段，便于观测回收窗口下的占用。
func (c *Caller) Segment() *Segment { return c.seg }
