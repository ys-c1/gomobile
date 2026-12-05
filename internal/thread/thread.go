// Package thread 把触碰界面状态的回调统一派发到单一亲和线程（主线程）。
//
// 背景：原生回调的线程归属未定义时，界面更新的安全性取决于调用方所在线程：
// 回调落到工作线程会偶发崩溃，跨线程刷新状态又会导致动画抖动。所有界面回调
// 经 Dispatcher 回到主线程，可同时消除这两类问题；高频回调改用 PostCoalesce
// 合并，避免任务挤占主线程。
package thread

import (
	"errors"
	"sync"
	"sync/atomic"
)

var (
	// ErrStopped 表示派发器已关闭，不再接收新任务。
	ErrStopped = errors.New("dispatcher stopped")
	// ErrQueueFull 表示有界队列已满，普通任务被拒绝。
	ErrQueueFull = errors.New("main queue full")
)

// Dispatcher 把任务串行派发到主线程。实现必须保证：
//   - 任务互不并发，普通任务按入队顺序执行；同 key 的合并任务以最新内容为准；
//   - 派发失败由调用方处理，绝不在调用线程原地补执行，否则会重新引入线程不亲和。
type Dispatcher interface {
	// Post 入队一个普通任务。
	Post(fn func()) error
	// PostCoalesce 入队可合并任务：同 key 已在排队时用 fn 覆盖旧任务，
	// 排队长度不增长，适配高频、只关心最新值的回调（如定位上报）。
	PostCoalesce(key string, fn func()) error
	// QueueLen 返回当前排队长度，用于主线程占用观测。
	QueueLen() int
	// Close 停止接收新任务；已入队任务排空后消费者退出，重复调用幂等。
	Close() error
}

// Config 配置 Loop。
type Config struct {
	// Capacity 是普通任务的队列上限，<=0 表示无界。
	// 合并任务只替换不增长，不会撑满队列。
	Capacity int
}

// task 是队列中的一项；key 非空表示可合并任务。
type task struct {
	key string
	fn  func()
}

// Loop 是单消费者串行队列，对应原生平台的主线程 Looper/Handler。
type Loop struct {
	mu      sync.Mutex
	cond    *sync.Cond
	queue   []*task
	index   map[string]*task // 合并键 -> 排队中的任务
	cap     int
	stopped bool
	dropped int64
	wg      sync.WaitGroup
}

// NewLoop 建队列并立即启动消费者 goroutine。
func NewLoop(cfg Config) *Loop {
	l := &Loop{index: map[string]*task{}, cap: cfg.Capacity}
	l.cond = sync.NewCond(&l.mu)
	l.wg.Add(1)
	go l.run()
	return l
}

// Post 实现 Dispatcher。
func (l *Loop) Post(fn func()) error {
	return l.enqueue(&task{fn: fn})
}

// PostCoalesce 实现 Dispatcher。
func (l *Loop) PostCoalesce(key string, fn func()) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopped {
		return ErrStopped
	}
	// 同 key 已在排队：折叠为最新内容，队列长度不变。
	if t, ok := l.index[key]; ok {
		t.fn = fn
		return nil
	}
	if err := l.growLocked(); err != nil {
		return err
	}
	t := &task{key: key, fn: fn}
	l.index[key] = t
	l.queue = append(l.queue, t)
	l.cond.Signal()
	return nil
}

func (l *Loop) enqueue(t *task) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopped {
		return ErrStopped
	}
	if err := l.growLocked(); err != nil {
		return err
	}
	l.queue = append(l.queue, t)
	l.cond.Signal()
	return nil
}

func (l *Loop) growLocked() error {
	if l.cap > 0 && len(l.queue) >= l.cap {
		atomic.AddInt64(&l.dropped, 1)
		return ErrQueueFull
	}
	return nil
}

func (l *Loop) run() {
	defer l.wg.Done()
	for {
		l.mu.Lock()
		for len(l.queue) == 0 && !l.stopped {
			l.cond.Wait()
		}
		if len(l.queue) == 0 {
			// stopped 且已排空：消费者退出。
			l.mu.Unlock()
			return
		}
		t := l.queue[0]
		l.queue = l.queue[1:]
		if t.key != "" {
			delete(l.index, t.key)
		}
		l.mu.Unlock()
		// 锁外执行，任务内部可以继续 Post。
		t.fn()
	}
}

// QueueLen 实现 Dispatcher。
func (l *Loop) QueueLen() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.queue)
}

// Dropped 返回因队列满被拒绝的普通任务累计数。
func (l *Loop) Dropped() int64 { return atomic.LoadInt64(&l.dropped) }

// Close 实现 Dispatcher：排空已入队任务后消费者退出。
// 不要在队列任务内部调用 Close，会自我等待死锁。
func (l *Loop) Close() error {
	l.mu.Lock()
	if l.stopped {
		l.mu.Unlock()
		return nil
	}
	l.stopped = true
	l.cond.Broadcast()
	l.mu.Unlock()
	l.wg.Wait()
	return nil
}

// Direct 不排队、在调用线程立即执行，用于调用方已确认身处主线程的场景，
// 以及不需要跳线程的测试。
type Direct struct{}

// Post 实现 Dispatcher。
func (Direct) Post(fn func()) error {
	fn()
	return nil
}

// PostCoalesce 实现 Dispatcher；无队列可折叠，直接执行最新内容。
func (Direct) PostCoalesce(_ string, fn func()) error {
	fn()
	return nil
}

// QueueLen 实现 Dispatcher。
func (Direct) QueueLen() int { return 0 }

// Close 实现 Dispatcher。
func (Direct) Close() error { return nil }
