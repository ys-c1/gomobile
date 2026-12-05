package notify

import (
	"sync"
	"testing"
	"time"

	"gomobile/internal/model"
)

type stubDP struct {
	mu    sync.Mutex
	posts int
	keys  []string
}

func (s *stubDP) Post(fn func()) error {
	s.mu.Lock()
	s.posts++
	s.mu.Unlock()
	fn()
	return nil
}
func (s *stubDP) PostCoalesce(key string, fn func()) error {
	s.mu.Lock()
	s.posts++
	s.keys = append(s.keys, key)
	s.mu.Unlock()
	fn()
	return nil
}
func (s *stubDP) QueueLen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.posts
}
func (s *stubDP) Close() error { return nil }

func newSched(t *testing.T, dp *stubDP) *Scheduler {
	t.Helper()
	s, err := New(4, 23, 7, dp)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDrainCallbacksOnePerNotification(t *testing.T) {
	dp := &stubDP{}
	s := newSched(t, dp)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 6; i++ {
		if err := s.Enqueue(Item{Title: "t", At: now}, now); err != nil {
			t.Fatal(err)
		}
	}
	titles := 0
	n := s.Drain(now, func(Item) { titles++ })
	if n != 4 || titles != 4 {
		t.Fatalf("上限内应发出 4 条且逐条回调，实发 %d 回调 %d", n, titles)
	}
	// 通知不可合并：必须走普通 Post 而非 PostCoalesce。
	if dp.posts != 4 || len(dp.keys) != 0 {
		t.Fatalf("每条通知一次普通派发，posts=%d coalesceKeys=%v", dp.posts, dp.keys)
	}
}

func TestDrainNilCallback(t *testing.T) {
	// 无回调路径：不触碰派发器，但发送/计数语义与有回调一致。
	// 用固定白天时间，避免本地时钟落入免打扰时段（23-7）。
	for i := 0; i < 2; i++ {
		s := newSched(t, &stubDP{})
		now := time.Date(2026, 12, 1, 12, i, 0, 0, time.UTC)
		if err := s.Enqueue(Item{Title: "t", At: now}, now); err != nil {
			t.Fatalf("入队失败: %v", err)
		}
		if n := s.Drain(now, nil); n != 1 {
			t.Fatalf("第 %d 个排程器无回调也应正常发出，实为 %d", i+1, n)
		}
	}
}

func TestQuietRejected(t *testing.T) {
	s := newSched(t, &stubDP{})
	quiet := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC)
	if err := s.Enqueue(Item{Title: "t", At: quiet}, quiet); err != model.ErrQuiet {
		t.Fatalf("免打扰时段应返回 ErrQuiet，实为 %v", err)
	}
}
