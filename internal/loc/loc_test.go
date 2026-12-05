package loc

import (
	"sync"
	"testing"

	"gomobile/internal/model"
)

type stubDP struct {
	mu     sync.Mutex
	posts  int
	keys   []string
	lastFn func()
}

func (s *stubDP) Post(fn func()) error {
	s.mu.Lock()
	s.posts++
	s.mu.Unlock()
	fn()
	return nil
}

// PostCoalesce 模拟合并：同 key 已在"排队"时只替换 fn，不增加计数。
func (s *stubDP) PostCoalesce(key string, fn func()) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.keys) == 0 || s.keys[len(s.keys)-1] != key || s.lastFn == nil {
		s.posts++
		s.keys = append(s.keys, key)
	}
	s.lastFn = fn // 折叠为最新内容
	return nil
}

func (s *stubDP) QueueLen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.posts
}
func (s *stubDP) Close() error { return nil }

func (s *stubDP) flush() {
	s.mu.Lock()
	fn := s.lastFn
	s.lastFn = nil
	s.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func newSampler(t *testing.T, dp *stubDP) *Sampler {
	t.Helper()
	s, err := New(1000, 10, 50, dp)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestFeedFiltersBeforeDispatch(t *testing.T) {
	dp := &stubDP{}
	s := newSampler(t, dp)
	// 精度不足：不派发。
	if err := s.Feed(model.Fix{Lat: 1, Lon: 1, AccuracyM: 99, AtMS: 0}, func(model.Fix) {}); err != nil {
		t.Fatal(err)
	}
	if dp.posts != 0 {
		t.Fatalf("被过滤的点不应派发，实为 %d", dp.posts)
	}
}

func TestFeedCoalescesHighFrequency(t *testing.T) {
	dp := &stubDP{}
	s := newSampler(t, dp)

	first := model.Fix{Lat: 31.2, Lon: 121.5, AccuracyM: 10, AtMS: 1000}
	second := model.Fix{Lat: 31.21, Lon: 121.5, AccuracyM: 10, AtMS: 2500}
	third := model.Fix{Lat: 31.22, Lon: 121.5, AccuracyM: 10, AtMS: 4000}
	var got model.Fix
	for _, f := range []model.Fix{first, second, third} {
		f := f
		if err := s.Feed(f, func(em model.Fix) { got = em }); err != nil {
			t.Fatal(err)
		}
	}
	// 三个有效点同 key 折叠：只占一个队列槽。
	if dp.posts != 1 {
		t.Fatalf("高频同 key 应合并为 1 个排队任务，实为 %d", dp.posts)
	}
	if len(dp.keys) != 1 || dp.keys[0] != emitKey {
		t.Fatalf("合并键应为 %q，实为 %v", emitKey, dp.keys)
	}
	dp.flush()
	if got.Lat != third.Lat {
		t.Fatalf("合并后界面应收到最新一帧，期望 lat=%v，实为 %v", third.Lat, got.Lat)
	}
}
