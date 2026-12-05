package thread

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLoopSerialOrder(t *testing.T) {
	l := NewLoop(Config{Capacity: 0}) // 无界：本测试验证顺序，不做背压
	defer l.Close()

	const n = 200
	var mu sync.Mutex
	got := make([]int, 0, n)
	done := make(chan struct{})
	for i := 0; i < n; i++ {
		i := i
		if err := l.Post(func() {
			mu.Lock()
			got = append(got, i)
			if len(got) == n {
				close(done)
			}
			mu.Unlock()
		}); err != nil {
			t.Fatalf("Post %d 失败: %v", i, err)
		}
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("任务未在时限内排空")
	}
	for i, v := range got {
		if v != i {
			t.Fatalf("普通任务应按入队顺序执行，位置 %d 实为 %d", i, v)
		}
	}
}

func TestLoopNoConcurrentExecution(t *testing.T) {
	l := NewLoop(Config{Capacity: 0}) // 无界：保证 100 个任务全部入队
	defer l.Close()

	var running int32
	var maxConcurrent int32
	const n = 100
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		_ = l.Post(func() {
			cur := atomic.AddInt32(&running, 1)
			for {
				m := atomic.LoadInt32(&maxConcurrent)
				if cur <= m || atomic.CompareAndSwapInt32(&maxConcurrent, m, cur) {
					break
				}
			}
			atomic.AddInt32(&running, -1)
			wg.Done()
		})
	}
	wg.Wait()
	if maxConcurrent != 1 {
		t.Fatalf("主线程任务必须串行，最大并发实为 %d", maxConcurrent)
	}
}

func TestLoopCoalesceQueueBounded(t *testing.T) {
	// 同 key 快速连发：队列长度始终不超过 1，且全部投递成功。
	l := NewLoop(Config{Capacity: 64})
	defer l.Close()

	var wg sync.WaitGroup
	wg.Add(1)
	const n = 50
	for i := 0; i < n; i++ {
		if err := l.PostCoalesce("loc:emit", func() {}); err != nil {
			t.Fatalf("PostCoalesce %d 失败: %v", i, err)
		}
		if l.QueueLen() > 1 {
			t.Fatalf("同 key 合并后队列长度不应超过 1，实为 %d", l.QueueLen())
		}
	}
	_ = l.Post(wg.Done)
	wg.Wait()
}

func TestLoopBoundedRejectAndDropped(t *testing.T) {
	// 容量 3：阻塞任务执行时已出队，投 3 条填满；第 4 条普通任务被拒，
	// 同 key 替换已有任务成功，新合并键仍被拒。
	l := NewLoop(Config{Capacity: 3})

	release := make(chan struct{})
	started := make(chan struct{})
	_ = l.Post(func() { close(started); <-release })
	<-started
	_ = l.Post(func() {})
	_ = l.Post(func() {})
	if err := l.PostCoalesce("k", func() {}); err != nil { // 占第 3 槽
		t.Fatalf("容量内合并入队不应拒绝: %v", err)
	}
	if err := l.Post(func() {}); err != ErrQueueFull {
		t.Fatalf("满队列应返回 ErrQueueFull，实为 %v", err)
	}
	if err := l.PostCoalesce("k", func() {}); err != nil {
		t.Fatalf("同 key 替换不应撑满队列: %v", err)
	}
	// 新合并键在满队列下与普通任务同样被拒。
	if err := l.PostCoalesce("other", func() {}); err != ErrQueueFull {
		t.Fatalf("新合并键遇满队列应返回 ErrQueueFull，实为 %v", err)
	}
	if l.Dropped() != 2 {
		t.Fatalf("丢弃计数应为 2（普通任务+新键），实为 %d", l.Dropped())
	}
	close(release)
	if err := l.Close(); err != nil { // 释放后再关闭，排空剩余任务
		t.Fatal(err)
	}
}

func TestLoopCloseRejectsAndDrains(t *testing.T) {
	l := NewLoop(Config{Capacity: 8})
	ran := int32(0)
	for i := 0; i < 4; i++ {
		_ = l.Post(func() { atomic.AddInt32(&ran, 1) })
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if ran != 4 {
		t.Fatalf("Close 应先排空已入队任务，实跑 %d", ran)
	}
	if err := l.Post(func() {}); err != ErrStopped {
		t.Fatalf("关闭后应返回 ErrStopped，实为 %v", err)
	}
	if err := l.PostCoalesce("k", func() {}); err != ErrStopped {
		t.Fatalf("关闭后合并投递也应拒绝，实为 %v", err)
	}
	if err := l.Close(); err != nil { // 幂等
		t.Fatalf("重复 Close 应幂等，实为 %v", err)
	}
}

func TestDirectExecutesInline(t *testing.T) {
	var d Direct
	ran := false
	if err := d.Post(func() { ran = true }); err != nil || !ran {
		t.Fatal("Direct.Post 应在当前线程立即执行")
	}
	coalesced := false
	if err := d.PostCoalesce("k", func() { coalesced = true }); err != nil || !coalesced {
		t.Fatal("Direct.PostCoalesce 应在当前线程立即执行")
	}
	if d.QueueLen() != 0 || d.Close() != nil {
		t.Fatal("Direct 静态值不对")
	}
}
