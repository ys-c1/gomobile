// Package perm 是权限状态机：未知时先排队，授权后一次性放行。
package perm

import (
	"sync"

	"gomobile/internal/model"
)

type entry struct {
	state   model.PermState
	pending []func(model.PermState)
}

// WaiterWrapper 在排队回调入队时包装它，典型用途是注入页面判活：
// 入队时登记代次令牌，Set 唤醒回调时先判活，页面已销毁/重建则跳过原回调。
// name 是权限名，cb 是原始唤醒回调（内部调用 Do 传入的任务）。
// 包装器不得回调 Machine 的方法，以免与 Machine 锁形成重入。
type WaiterWrapper func(name string, cb func(model.PermState)) func(model.PermState)

// Machine 管一组权限。
type Machine struct {
	mu      sync.Mutex
	m       map[string]*entry
	wrapper WaiterWrapper
}

// New 建状态机。
func New() *Machine { return &Machine{m: map[string]*entry{}} }

// SetWaiterWrapper 设置排队回调包装器；传 nil 取消包装。
// 应在首次 Do 之前、由装配层（api.New）调用。
func (p *Machine) SetWaiterWrapper(w WaiterWrapper) {
	p.mu.Lock()
	p.wrapper = w
	p.mu.Unlock()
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
		fn(st)
	}
	return true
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
	waiter := func(model.PermState) { _ = fn() }
	p.mu.Lock()
	if p.m[name] == nil {
		p.m[name] = &entry{state: model.Unknown}
	}
	// 包装器（如页面判活）在入队前定型；约定包装器不得回调 Machine，
	// 因此在持锁期间调用也不会重入死锁。
	if p.wrapper != nil {
		waiter = p.wrapper(name, waiter)
	}
	p.m[name].pending = append(p.m[name].pending, waiter)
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
