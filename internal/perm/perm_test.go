package perm

import (
	"sync"
	"sync/atomic"
	"testing"

	"gomobile/internal/model"
)

// 排队中的动作只能在最终状态为 Granted 时执行；拒绝时不能执行。
func TestQueuedActionNotRunWhenDenied(t *testing.T) {
	m := New()
	var ran int32
	if now, err := m.Do("mic", func() error { atomic.AddInt32(&ran, 1); return nil }); now || err != nil {
		t.Fatalf("未知状态下不应立即执行：now=%v err=%v", now, err)
	}
	if n := m.Pending("mic"); n != 1 {
		t.Fatalf("应有一条排队，实为 %d", n)
	}
	m.Set("mic", model.Denied)
	if got := atomic.LoadInt32(&ran); got != 0 {
		t.Fatalf("拒绝后排队动作不应执行，实为 %d 次", got)
	}
}

// 同一权限的并发请求共享同一次状态广播，授权后每个等待方各执行一次。
func TestConcurrentWaitersShareOneGrant(t *testing.T) {
	m := New()
	const n = 16
	var ran int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			now, err := m.Do("mic", func() error { atomic.AddInt32(&ran, 1); return nil })
			if now {
				t.Errorf("未知状态下不应立即执行")
			}
			if err != nil {
				t.Errorf("排队不应返回错误：%v", err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if got := m.Pending("mic"); got != n {
		t.Fatalf("应有 %d 条排队，实为 %d", n, got)
	}
	m.Set("mic", model.Granted)
	if got := atomic.LoadInt32(&ran); got != n {
		t.Fatalf("授权后应执行 %d 次，实为 %d", n, got)
	}
	if got := m.Pending("mic"); got != 0 {
		t.Fatalf("授权后排队应清空，实为 %d", got)
	}
}

// 已拒绝状态下直接返回错误，不排队。
func TestDeniedReturnsError(t *testing.T) {
	m := New()
	m.Set("mic", model.Denied)
	now, err := m.Do("mic", func() error { return nil })
	if now || err != model.ErrDenied {
		t.Fatalf("应为立即拒绝：now=%v err=%v", now, err)
	}
}
