// Package perm 是权限状态机：未知时先排队，授权后一次性放行。
// waiter 的执行触碰界面状态（权限按钮、引导态），统一派发到主线程，
// 不随 Set 的调用方所在线程而变。
package perm

import (
	"sync"

	"gomobile/internal/model"
	"gomobile/internal/thread"
)

type entry struct {
	state   model.PermState
	pending []func(model.PermState)
}

// Machine 管一组权限。
type Machine struct {
	mu sync.Mutex
	m  map[string]*entry
	dp thread.Dispatcher
}

// New 建状态机；dp 为 nil 时回退为调用线程直接执行（仅用于无界面环境）。
func New(dp thread.Dispatcher) *Machine {
	if dp == nil {
		dp = thread.Direct{}
	}
	return &Machine{m: map[string]*entry{}, dp: dp}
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

// Set 设置状态并唤醒排队者。返回 false 表示状态未变化。
// waiter 经主线程派发；派发被拒绝（队列关闭/满）时 waiter 不执行，
// 也不会回退到调用线程补跑，以免重新引入线程不亲和。
func (p *Machine) Set(name string, st model.PermState) bool {
	p.mu.Lock()
	if p.m[name] == nil {
		p.m[name] = &entry{state: model.Unknown}
	}
	e := p.m[name]
	if e.state == st {
		p.mu.Unlock()
		return false
	}
	e.state = st
	waiters := append([]func(model.PermState){}, e.pending...)
	e.pending = nil
	p.mu.Unlock()
	for _, fn := range waiters {
		fn := fn
		_ = p.dp.Post(func() { fn(st) })
	}
	return true
}

// Do 在权限就绪时执行 fn；未知时排队，拒绝时立即返回错误。
// 返回是否立即执行。立即执行发生在调用线程（通常本就由主线程发起调用）；
// 排队后的执行由 Set 派发到主线程。
func (p *Machine) Do(name string, fn func() error) (bool, error) {
	st := p.State(name)
	if st == model.Granted {
		return true, fn()
	}
	if st == model.Denied || st == model.Restricted {
		return false, model.ErrDenied
	}
	p.mu.Lock()
	if p.m[name] == nil {
		p.m[name] = &entry{state: model.Unknown}
	}
	p.m[name].pending = append(p.m[name].pending, func(model.PermState) { _ = fn() })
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
