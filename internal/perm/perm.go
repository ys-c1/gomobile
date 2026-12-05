// Package perm 是权限状态机：未知时先排队，授权后一次性放行。
//
// 运行中的权限变更（用户在系统设置里撤销）通过订阅回调即时下发，
// 不做定时轮询——轮询的代价是周期性唤醒耗电，以及最坏一个周期的残留延迟。
package perm

import (
	"sync"

	"gomobile/internal/model"
)

type entry struct {
	state     model.PermState
	pending   []func()
	listeners map[int]func(model.PermState)
}

// Machine 管一组权限。
type Machine struct {
	mu sync.Mutex
	m  map[string]*entry
	// seq 给每个订阅发唯一编号，删除订阅时按编号定位。
	seq int
}

// New 建状态机。
func New() *Machine { return &Machine{m: map[string]*entry{}} }

func (p *Machine) getOrCreate(name string) *entry {
	if p.m[name] == nil {
		p.m[name] = &entry{state: model.Unknown, listeners: map[int]func(model.PermState){}}
	}
	return p.m[name]
}

// State 返回当前状态。
func (p *Machine) State(name string) model.PermState {
	p.mu.Lock()
	defer p.mu.Unlock()
	if e, ok := p.m[name]; ok {
		return e.state
	}
	return model.Unknown
}

// Set 设置状态并唤醒排队者与订阅者。返回 false 表示状态未变化。
//
// 排队任务只在授权（Granted）时放行；撤销（Denied/Restricted）时直接丢弃，
// 否则排队中的定位请求会在权限撤销后继续跑，绿点就消不掉。
// 订阅回调一律在锁外执行，避免回调里再次进入状态机造成死锁。
func (p *Machine) Set(name string, st model.PermState) bool {
	p.mu.Lock()
	e := p.getOrCreate(name)
	if e.state == st {
		p.mu.Unlock()
		return false
	}
	e.state = st
	var waiters []func()
	if st == model.Granted {
		waiters = append(waiters, e.pending...)
	}
	e.pending = nil
	subs := make([]func(model.PermState), 0, len(e.listeners))
	for _, fn := range e.listeners {
		subs = append(subs, fn)
	}
	p.mu.Unlock()
	for _, fn := range waiters {
		fn()
	}
	for _, fn := range subs {
		fn(st)
	}
	return true
}

// Subscribe 订阅某权限的状态变更，返回取消订阅的函数。
//
// 订阅建立时先按当前状态回放一次：调用方（如降级驱动器）据此初始化，
// 不必假设权限一定从未知开始。之后每次真正发生变更都会收到回调。
// 若订阅的是已撤销的权限，回放即触发降级，绿点在订阅当下就被纠正。
func (p *Machine) Subscribe(name string, fn func(model.PermState)) (cancel func()) {
	p.mu.Lock()
	e := p.getOrCreate(name)
	p.seq++
	id := p.seq
	e.listeners[id] = fn
	cur := e.state
	p.mu.Unlock()
	fn(cur)
	return func() {
		p.mu.Lock()
		if e, ok := p.m[name]; ok {
			delete(e.listeners, id)
		}
		p.mu.Unlock()
	}
}

// Do 在权限就绪时执行 fn；未知时排队，拒绝时立即返回错误。
// 返回是否立即执行。
func (p *Machine) Do(name string, fn func() error) (bool, error) {
	st := p.State(name)
	if st == model.Granted {
		return true, fn()
	}
	if st == model.Denied || st == model.Restricted {
		return false, model.ErrDenied
	}
	p.mu.Lock()
	e := p.getOrCreate(name)
	e.pending = append(e.pending, func() { _ = fn() })
	p.mu.Unlock()
	return false, nil
}

// Pending 返回某权限的排队数量。
func (p *Machine) Pending(name string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if e, ok := p.m[name]; ok {
		return len(e.pending)
	}
	return 0
}
