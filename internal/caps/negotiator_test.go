package caps

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func snap(ver string, methods ...string) Snapshot {
	m := map[string]bool{}
	for _, x := range methods {
		m[x] = true
	}
	return Snapshot{NativeVersion: ver, Supported: m, At: time.Now()}
}

func TestLegacyMethodsBypassNegotiation(t *testing.T) {
	calls := 0
	n := New(func() (Snapshot, error) { calls++; return snap("v1.0", "vibrate"), nil }, Options{TTL: time.Minute})
	// Gen1 基线方法免协商，且不应触发探测。
	if !n.Supported("vibrate") {
		t.Fatal("Gen1 基线方法应免协商直接放行")
	}
	if calls != 0 {
		t.Fatalf("免协商方法不应触发探测，实际探测 %d 次", calls)
	}
	if MustNegotiate("vibrate") {
		t.Fatal("vibrate 不应要求协商")
	}
}

func TestGen2NegotiationAndCache(t *testing.T) {
	calls := 0
	n := New(func() (Snapshot, error) {
		calls++
		return snap("v2.0", "deeplink.parse", "offline.enqueue"), nil
	}, Options{TTL: time.Minute})

	if !MustNegotiate("deeplink.parse") {
		t.Fatal("deeplink.parse 必须先协商")
	}
	for i := 0; i < 100; i++ {
		if !n.Supported("deeplink.parse") {
			t.Fatal("原生支持的方法应放行")
		}
		if n.Supported("ssr.render") {
			t.Fatal("能力位里没有的方法应判不支持")
		}
	}
	if calls != 1 {
		t.Fatalf("能力位必须缓存，100 次调用应只探测 1 次，实际 %d 次", calls)
	}
	if n.ProbeCount() != 1 || n.CachedVersion() != "v2.0" {
		t.Fatalf("缓存状态异常: count=%d ver=%q", n.ProbeCount(), n.CachedVersion())
	}
}

func TestUnknownMethodFailsClosed(t *testing.T) {
	n := New(func() (Snapshot, error) { return snap("v9", "anything"), nil }, Options{TTL: time.Minute})
	if !MustNegotiate("brand.new.method") {
		t.Fatal("未登记方法必须按必须协商处理")
	}
	if n.Supported("brand.new.method") {
		t.Fatal("未登记方法即使原生声称支持也应 fail-closed——能力位之外不可盲调")
	}
}

func TestProbeFailureFailsClosedAndRetries(t *testing.T) {
	calls := 0
	n := New(func() (Snapshot, error) {
		calls++
		if calls == 1 {
			return Snapshot{}, errors.New("原生无响应")
		}
		return snap("v2.0", "deeplink.parse"), nil
	}, Options{TTL: time.Minute})

	if n.Supported("deeplink.parse") {
		t.Fatal("探测失败必须 fail-closed，不能放行")
	}
	if n.CachedVersion() != "" {
		t.Fatal("探测失败不应留下缓存")
	}
	// 下次调用应重新探测，而不是永久卡在失败态。
	if !n.Supported("deeplink.parse") || calls != 2 {
		t.Fatalf("失败后应可重试，calls=%d", calls)
	}
}

func TestVersionChangeInvalidatesCache(t *testing.T) {
	ver := "v2.0"
	calls := 0
	n := New(func() (Snapshot, error) {
		calls++
		if calls == 1 {
			return snap("v2.0", "deeplink.parse"), nil
		}
		// 热升级后的新原生：多了 ssr.render。
		return snap("v3.0", "deeplink.parse", "ssr.render"), nil
	}, Options{TTL: time.Hour}).WithVersion(func() string { return ver })

	if !n.Supported("deeplink.parse") || calls != 1 {
		t.Fatal("首次调用应探测一次")
	}
	// 版本没变，TTL 未到：继续吃缓存。
	if !n.Supported("deeplink.parse") || calls != 1 {
		t.Fatal("版本未变不应重新探测")
	}
	ver = "v3.0" // 模拟原生热升级
	if !n.Supported("ssr.render") || calls != 2 {
		t.Fatalf("版本变化后缓存必须作废并重新探测，calls=%d", calls)
	}
	if n.CachedVersion() != "v3.0" {
		t.Fatalf("缓存应指向新版本，实为 %q", n.CachedVersion())
	}
}

func TestTTLExpiry(t *testing.T) {
	base := time.Now()
	now := base
	calls := 0
	n := New(func() (Snapshot, error) {
		calls++
		s := snap("v2.0", "deeplink.parse")
		s.At = now
		return s, nil
	}, Options{TTL: 10 * time.Millisecond})
	// 用时钟钩子替代 sleep：通过直接推进 TTL 判断逻辑不便注入，这里用短 TTL + 真实等待。
	if !n.Supported("deeplink.parse") || calls != 1 {
		t.Fatal("首次探测失败")
	}
	time.Sleep(25 * time.Millisecond)
	if !n.Supported("deeplink.parse") || calls != 2 {
		t.Fatalf("TTL 到期后必须重新探测，calls=%d", calls)
	}
}

func TestExplicitInvalidate(t *testing.T) {
	calls := 0
	n := New(func() (Snapshot, error) {
		calls++
		return snap("v2.0", "deeplink.parse"), nil
	}, Options{TTL: time.Hour})
	_ = n.Supported("deeplink.parse")
	n.Invalidate() // App 回前台 / 原生进程重建
	_ = n.Supported("deeplink.parse")
	if calls != 2 {
		t.Fatalf("显式作废后应重新探测，calls=%d", calls)
	}
}

func TestNilProbeDegradesEverything(t *testing.T) {
	n := New(nil, Options{TTL: time.Minute})
	if n.Supported("deeplink.parse") || n.Supported("vibrate") == false {
		t.Fatal("无探针时：可协商方法全降级，基线方法仍放行")
	}
}

func TestConcurrentFirstCallCoalescesToOneProbe(t *testing.T) {
	var calls int64
	n := New(func() (Snapshot, error) {
		atomic.AddInt64(&calls, 1)
		time.Sleep(20 * time.Millisecond) // 放大并发窗口
		return snap("v2.0", "deeplink.parse"), nil
	}, Options{TTL: time.Minute})

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !n.Supported("deeplink.parse") {
				t.Error("并发协商结果应一致放行")
			}
		}()
	}
	wg.Wait()
	if calls != 1 {
		t.Fatalf("首帧并发调用必须合并为一次探测，实际 %d 次", calls)
	}
}
