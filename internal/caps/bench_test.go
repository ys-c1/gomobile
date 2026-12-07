package caps

import (
	"sync/atomic"
	"testing"
	"time"
)

// BenchmarkSupportedCacheHit 缓存命中时的能力位查询成本（首帧热路径）。
func BenchmarkSupportedCacheHit(b *testing.B) {
	var probes int64
	n := New(func() (Snapshot, error) {
		atomic.AddInt64(&probes, 1)
		return snap("v2.0", "deeplink.parse"), nil
	}, Options{TTL: time.Hour})
	_ = n.Supported("deeplink.parse") // 预热
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = n.Supported("deeplink.parse")
	}
	if probes != 1 {
		b.Fatalf("基准过程中只允许一次探测，实为 %d", probes)
	}
}

// BenchmarkLegacyCheck Gen1 基线方法的免协商检查成本。
func BenchmarkLegacyCheck(b *testing.B) {
	n := New(func() (Snapshot, error) { return snap("v1"), nil }, Options{TTL: time.Hour})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = n.Supported("vibrate")
	}
}
