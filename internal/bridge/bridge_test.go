package bridge

import (
	"errors"
	"sync"
	"testing"
	"time"

	"gomobile/internal/model"
)

// stubDP 记录派发行为，验证触点确实经过 Dispatcher 而非当前线程直跑。
type stubDP struct {
	mu     sync.Mutex
	posts  int
	keys   []string
	latest map[string]struct{}
	fail   error
}

func newStub() *stubDP { return &stubDP{latest: map[string]struct{}{}} }

func (s *stubDP) Post(fn func()) error {
	s.mu.Lock()
	if s.fail != nil {
		err := s.fail
		s.mu.Unlock()
		return err
	}
	s.posts++
	s.mu.Unlock()
	fn()
	return nil
}

func (s *stubDP) PostCoalesce(key string, fn func()) error {
	s.mu.Lock()
	if s.fail != nil {
		err := s.fail
		s.mu.Unlock()
		return err
	}
	s.posts++
	s.keys = append(s.keys, key)
	s.latest[key] = struct{}{}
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

func TestDeliverGoesThroughDispatcher(t *testing.T) {
	dp := newStub()
	c := New(50*time.Millisecond, dp)
	id, ch := c.Begin()

	if err := c.Deliver(model.Reply{ID: id, Payload: "pong"}); err != nil {
		t.Fatalf("派发到主线程不应报错: %v", err)
	}
	if dp.posts != 1 {
		t.Fatalf("回包必须经主线程派发，派发次数 %d", dp.posts)
	}
	r := <-ch
	if r.Payload != "pong" {
		t.Fatalf("回包内容不对：%s", r.Payload)
	}
}

func TestDeliverRejectedNotRunOnCaller(t *testing.T) {
	dp := newStub()
	dp.fail = errors.New("queue full")
	c := New(50*time.Millisecond, dp)
	id, ch := c.Begin()

	if err := c.Deliver(model.Reply{ID: id}); err == nil {
		t.Fatal("派发被拒应向上返回错误")
	}
	if c.Inflight() != 1 {
		t.Fatalf("被拒回包不得写入通道，在途应仍为 1，实为 %d", c.Inflight())
	}
	select {
	case <-ch:
		t.Fatal("被拒回包不应到达等待通道")
	default:
	}
}

func TestDeliverUnknownIDDropped(t *testing.T) {
	dp := newStub()
	c := New(50*time.Millisecond, dp)
	// 未知 ID 不报错（已成功派发到主线程），但配对不到在途请求，静默丢弃。
	if err := c.Deliver(model.Reply{ID: "nope"}); err != nil {
		t.Fatalf("未知 ID 的派发本身不应报错: %v", err)
	}
	if dp.posts != 1 {
		t.Fatalf("仍应占一次主线程派发，实为 %d", dp.posts)
	}
}
