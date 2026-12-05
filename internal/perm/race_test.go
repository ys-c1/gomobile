package perm

import (
	"sync"
	"sync/atomic"
	"testing"

	"gomobile/internal/model"
)

// 并发 Do 与 Set 竞态下，每个 Do 都必须恰好执行一次：
// 授权前调用者排队，授权后由回调补跑；不得有排队者被漏掉。
func TestNoLostWakeupUnderRace(t *testing.T) {
	for iter := 0; iter < 200; iter++ {
		m := New()
		const n = 8
		var ran int32
		var wg sync.WaitGroup
		start := make(chan struct{})
		done := make(chan struct{})
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, _ = m.Do("mic", func() error { atomic.AddInt32(&ran, 1); return nil })
			}()
		}
		go func() {
			<-start
			m.Set("mic", model.Granted)
			close(done)
		}()
		close(start)
		wg.Wait()
		<-done
		if got := atomic.LoadInt32(&ran); got != n {
			t.Fatalf("iter %d: 每个 Do 都应执行一次，实为 %d/%d", iter, got, n)
		}
		if got := m.Pending("mic"); got != 0 {
			t.Fatalf("iter %d: 授权后不应残留排队，实为 %d", iter, got)
		}
	}
}
