// Package bridge 做请求-回包配对，带超时与乱序容忍。
package bridge

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"gomobile/internal/model"
)

// Caller 维护在途请求。
type Caller struct {
	mu      sync.Mutex
	seq     int64
	pending map[string]chan model.Reply
	timeout time.Duration
}

// New 建调用器。
func New(timeout time.Duration) *Caller {
	return &Caller{pending: map[string]chan model.Reply{}, timeout: timeout}
}

// NextID 生成递增 ID。
func (c *Caller) NextID() string {
	n := atomic.AddInt64(&c.seq, 1)
	return fmt.Sprintf("m%d", n)
}

// Begin 登记一个在途请求并返回 ID 与等待通道。
func (c *Caller) Begin() (string, chan model.Reply) {
	id := c.NextID()
	ch := make(chan model.Reply, 1)
	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()
	return id, ch
}

// Wait 等回包，超时返回错误并清理。
func (c *Caller) Wait(id string, ch chan model.Reply) (model.Reply, error) {
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()
	select {
	case r := <-ch:
		return r, r.Err
	case <-time.After(c.timeout):
		return model.Reply{ID: id}, model.ErrTimeout
	}
}

// Deliver 投递回包；找不到 ID 返回 false（乱序或已超时）。
func (c *Caller) Deliver(r model.Reply) bool {
	c.mu.Lock()
	ch, ok := c.pending[r.ID]
	c.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case ch <- r:
	default:
	}
	return true
}

// Inflight 返回在途数。
func (c *Caller) Inflight() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.pending)
}
