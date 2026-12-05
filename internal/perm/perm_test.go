package perm

import (
	"sync"
	"testing"

	"gomobile/internal/model"
)

// TestSetWaiterWrapperWrapsQueuedCallback 验证排队回调在入队时被包装，
// Set 唤醒的是包装后的回调，且包装器能拿到权限名。
func TestSetWaiterWrapperWrapsQueuedCallback(t *testing.T) {
	m := New()
	var mu sync.Mutex
	var wrappedName string
	var invoked bool

	m.SetWaiterWrapper(func(name string, cb func(model.PermState)) func(model.PermState) {
		return func(st model.PermState) {
			mu.Lock()
			wrappedName = name
			mu.Unlock()
			cb(st)
			mu.Lock()
			invoked = true
			mu.Unlock()
		}
	})

	ran := 0
	if now, err := m.Do("mic", func() error { ran++; return nil }); now || err != nil {
		t.Fatalf("未知状态应排队：now=%v err=%v", now, err)
	}
	if m.Pending("mic") != 1 {
		t.Fatalf("排队数应为 1，实为 %d", m.Pending("mic"))
	}
	if !m.Set("mic", model.Granted) {
		t.Fatal("Unknown -> Granted 应返回 true")
	}
	if ran != 1 {
		t.Fatalf("原始任务应执行一次，实为 %d", ran)
	}
	mu.Lock()
	defer mu.Unlock()
	if wrappedName != "mic" || !invoked {
		t.Fatalf("包装回调应被唤醒且带权限名：name=%q invoked=%v", wrappedName, invoked)
	}
}

// TestWaiterWrapperNilRestoresDefault 验证传 nil 后排队回调走默认直接执行路径。
func TestWaiterWrapperNilRestoresDefault(t *testing.T) {
	m := New()
	m.SetWaiterWrapper(func(string, func(model.PermState)) func(model.PermState) {
		return func(model.PermState) { t.Fatal("不应使用旧包装器") }
	})
	m.SetWaiterWrapper(nil)

	ran := 0
	if _, err := m.Do("cam", func() error { ran++; return nil }); err != nil {
		t.Fatal(err)
	}
	m.Set("cam", model.Denied) // 注意：排队的是 Unknown 时的等待者；Denied 也会唤醒
	if ran != 1 {
		t.Fatalf("取消包装后原始回调应正常执行，实为 %d", ran)
	}
}
