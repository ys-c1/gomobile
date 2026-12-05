package perm

import (
	"sync"
	"testing"

	"gomobile/internal/model"
)

type stubDP struct {
	mu    sync.Mutex
	posts int
}

func (s *stubDP) Post(fn func()) error {
	s.mu.Lock()
	s.posts++
	s.mu.Unlock()
	fn()
	return nil
}
func (s *stubDP) PostCoalesce(_ string, fn func()) error { return s.Post(fn) }
func (s *stubDP) QueueLen() int                          { return 0 }
func (s *stubDP) Close() error                           { return nil }

func TestWaiterDispatchedOnGrant(t *testing.T) {
	dp := &stubDP{}
	p := New(dp)
	ran := 0
	if now, _ := p.Do("mic", func() error { ran++; return nil }); now {
		t.Fatal("未知状态不应立即执行")
	}
	if !p.Set("mic", model.Granted) {
		t.Fatal("授权应触发状态变化")
	}
	if ran != 1 {
		t.Fatalf("授权后 waiter 应执行一次，实为 %d", ran)
	}
	if dp.posts != 1 {
		t.Fatalf("waiter 必须经主线程派发，派发次数 %d", dp.posts)
	}
}

func TestNoDispatchOnSameState(t *testing.T) {
	dp := &stubDP{}
	p := New(dp)
	p.Set("cam", model.Granted)
	dp.posts = 0
	if p.Set("cam", model.Granted) {
		t.Fatal("相同状态应返回 false")
	}
	if dp.posts != 0 {
		t.Fatalf("状态未变化不应派发，实为 %d 次", dp.posts)
	}
}

func TestDeniedBypassesQueue(t *testing.T) {
	p := New(&stubDP{})
	if _, err := p.Do("loc", func() error { return nil }); err != nil {
		t.Fatalf("首次未知状态应排队，实为 %v", err)
	}
	p.Set("loc", model.Denied)
	if _, err := p.Do("loc", func() error { return nil }); err != model.ErrDenied {
		t.Fatalf("拒绝后应立即返回 ErrDenied，实为 %v", err)
	}
}
