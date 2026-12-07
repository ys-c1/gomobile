package readsync

import (
	"context"
	"fmt"
	"testing"
)

// BenchmarkDuplicateClick 测量“对已读通知再次点击”的本机幂等路径。
// 这是同步后用户重复点击的真实热路径：不发网络、不写队列。
func BenchmarkDuplicateClick(b *testing.B) {
	m := NewManager(Config{UserID: "u1", DeviceID: "phone", Transport: NewServer()})
	if _, err := m.MarkRead("n-dup", WithReadAtMS(1)); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = m.MarkRead("n-dup")
	}
}

// BenchmarkMarkReadNew 测量首次已读（本机落表 + 入 outbox）。
func BenchmarkMarkReadNew(b *testing.B) {
	m := NewManager(Config{UserID: "u1", DeviceID: "phone", Transport: NewServer()})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = m.MarkRead(fmt.Sprintf("n-%d", i))
	}
}

// BenchmarkPullInMemory 测量一次增量拉取的服务端处理开销（无注入延迟）。
func BenchmarkPullInMemory(b *testing.B) {
	srv := NewServer()
	for i := 0; i < 1000; i++ {
		_, _ = srv.PostRead(context.Background(), []Receipt{{
			UserID: "u1", NotificationID: fmt.Sprintf("n-%d", i),
			DeviceID: "phone", OpID: fmt.Sprintf("op-%d", i), ReadAtMS: int64(i + 1),
		}})
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cursor := int64((i % 1000) + 1)
		_, _ = srv.Pull(context.Background(), "u1", "tablet", cursor)
	}
}
