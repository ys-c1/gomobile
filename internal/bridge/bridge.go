// Package bridge 做请求-回包配对，带超时与乱序容忍。
// 原生回包的线程归属未定义，Deliver 把回包处理统一派发到主线程，
// 界面侧拿到的 Reply 回调永远在主线程执行。
package bridge

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"gomobile/internal/model"
	"gomobile/internal/thread"
)

// Caller 维护在途请求。
type Caller struct {
	mu      sync.Mutex
	seq     int64
	pending map[string]chan model.Reply
	timeout time.Duration
	dp      thread.Dispatcher
}

// New 建调用器；dp 为 nil 时回退为调用线程直接执行（仅用于无界面环境）。
func New(timeout time.Duration, dp thread.Dispatcher) *Caller {
	if dp == nil {
		dp = thread.Direct{}
	}
	return &Caller{pending: map[string]chan model.Reply{}, timeout: timeout, dp: dp}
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

// Deliver 投递回包。通道写入派发到主线程执行，因此调用方可处于任意线程。
// 返回的 error 仅表达是否成功派发到主线程队列（队列关闭/满时非空）；
// 回包能否配对到在途请求（乱序、已超时）由 Wait 侧自然体现，
// 不在此同步返回——派发是异步的，配对结果此刻尚未发生。
func (c *Caller) Deliver(r model.Reply) error {
	return c.dp.Post(func() { c.deliverNow(r) })
}

// deliverNow 在当前线程直接写通道，是 Deliver 的实际动作，
// 也供无界面环境与测试做确定性配对。找不到 ID 时静默丢弃（乱序或已超时）。
func (c *Caller) deliverNow(r model.Reply) {
	c.mu.Lock()
	ch, ok := c.pending[r.ID]
	c.mu.Unlock()
	if !ok {
		return
	}
	select {
	case ch <- r:
	default:
	}
}

// Inflight 返回在途数。
func (c *Caller) Inflight() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.pending)
}
