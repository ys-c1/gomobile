package shortlink

import (
	"context"
	"sync"
	"time"

	"gomobile/internal/model"
)

// ErrTokenExists 是短码撞键时存储层返回的哨兵，Service 据此换码重试。
var ErrTokenExists = memError("短码已存在")

type memError string

func (e memError) Error() string { return string(e) }

// MemStore 是进程内内存实现，带惰性过期与定时清扫，测试与单机演示用。
type MemStore struct {
	mu      sync.Mutex
	entries map[string]Entry
	ttls    map[string]time.Duration
}

// NewMemStore 建内存存储。
func NewMemStore() *MemStore {
	return &MemStore{entries: map[string]Entry{}, ttls: map[string]time.Duration{}}
}

// Put 写入；短码已存在返回 ErrTokenExists，ttl 非正拒绝。
func (m *MemStore) Put(_ context.Context, e Entry, ttl time.Duration) error {
	if ttl <= 0 {
		return model.ErrBadOption
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.entries[e.Token]; ok {
		return ErrTokenExists
	}
	m.entries[e.Token] = e
	m.ttls[e.Token] = ttl
	return nil
}

// Get 取回；不存在或已过期返回 ErrNotFound，并顺手清掉过期记录。
func (m *MemStore) Get(_ context.Context, token string) (Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[token]
	if !ok {
		return Entry{}, ErrNotFound
	}
	if !e.Alive(time.Now()) {
		delete(m.entries, token)
		delete(m.ttls, token)
		return Entry{}, ErrNotFound
	}
	return e, nil
}

// Del 删除；不存在不算错。
func (m *MemStore) Del(_ context.Context, token string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.entries, token)
	delete(m.ttls, token)
	return nil
}

// Sweep 主动清扫全部过期记录，返回清掉的条数，可挂定时任务。
func (m *MemStore) Sweep(now time.Time) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	removed := 0
	for token, e := range m.entries {
		if !e.Alive(now) {
			delete(m.entries, token)
			delete(m.ttls, token)
			removed++
		}
	}
	return removed
}

// Len 返回当前存储条数（含未过期记录）。
func (m *MemStore) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.entries)
}
