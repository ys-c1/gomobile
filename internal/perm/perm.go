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

// Machine 管一组权限。
type Machine struct {
	mu sync.Mutex
	m  map[string]*entry
}

// New 建状态机。
func New() *Machine { return &Machine{m: map[string]*entry{}} }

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
//
// 读状态与入队必须在同一把锁内完成：先读后排队会让 Set 的授权落在两者之间，
// 排队的等待方再也等不到广播。排队动作也只在最终状态为 Granted 时执行。
func (p *Machine) Do(name string, fn func() error) (bool, error) {
	p.mu.Lock()
	e := p.m[name]
	if e == nil {
		e = &entry{state: model.Unknown}
		p.m[name] = e
	}
	switch e.state {
	case model.Granted:
		p.mu.Unlock()
		return true, fn()
	case model.Denied, model.Restricted:
		p.mu.Unlock()
		return false, model.ErrDenied
	}
	e.pending = append(e.pending, func(st model.PermState) {
		if st == model.Granted {
			_ = fn()
		}
	})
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
