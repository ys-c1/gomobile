package notify

import (
	"errors"
	"testing"
	"time"

	"gomobile/internal/model"
	"gomobile/internal/telemetry"
)

var day = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func TestEnqueueRejectsDuplicateID(t *testing.T) {
	s, _ := New(10, 0, 0)
	if err := s.Enqueue(Item{ID: "a", Title: "t"}, day); err != nil {
		t.Fatal(err)
	}
	if err := s.Enqueue(Item{ID: "a", Title: "t"}, day); !errors.Is(err, model.ErrDuplicate) {
		t.Fatalf("重复消息号应被拒，实为 %v", err)
	}
	// 失败的首次发送也不允许换号重排，必须走 Retry。
	if err := s.Enqueue(Item{ID: "b", Title: "t"}, day); err != nil {
		t.Fatal(err)
	}
	s.Drain(day)
	if err := s.Enqueue(Item{ID: "b", Title: "t"}, day); !errors.Is(err, model.ErrDuplicate) {
		t.Fatalf("已发送过的消息号不应重新排程，实为 %v", err)
	}
}

func TestRetryKeepsOneLogicalMessage(t *testing.T) {
	s, _ := New(10, 0, 0)
	tel := telemetry.New(32)
	s.SetRecorder(tel)
	defer tel.Close()

	if err := s.Enqueue(Item{ID: "x", Title: "t"}, day); err != nil {
		t.Fatal(err)
	}
	if got := s.Drain(day); len(got) != 1 || got[0].Attempt != 1 {
		t.Fatalf("首发应为第 1 次尝试：%+v", got)
	}
	s.MarkFailed("x", day)
	// 没有首发记录时不允许“重试”。
	if err := s.Retry(Item{ID: "nope", Title: "t"}, day); err == nil {
		t.Fatal("无首发记录的号不应能重试")
	}
	if err := s.Retry(Item{ID: "x", Title: "t"}, day); err != nil {
		t.Fatal(err)
	}
	got := s.Drain(day.Add(5 * time.Second))
	if len(got) != 1 || got[0].Attempt != 2 {
		t.Fatalf("重试应为第 2 次尝试：%+v", got)
	}
	s.MarkDelivered("x", day.Add(6*time.Second))

	tel.Flush()
	rep := tel.Snapshot()
	if rep.Dispatched != 1 || rep.Failed != 1 || rep.Delivered != 1 {
		t.Fatalf("重试不应记成两条：%+v", rep)
	}
	if rep.Inbound != 1 || rep.DeliveryComplete != 1 || rep.Orphan != 0 {
		t.Fatalf("重试后仍是一条可归因的链路：%+v", rep)
	}
}

func TestRetryCap(t *testing.T) {
	s, _ := New(100, 0, 0)
	if err := s.Enqueue(Item{ID: "c", Title: "t"}, day); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxAttempts; i++ {
		s.Drain(day)
		if err := s.Retry(Item{ID: "c", Title: "t"}, day); err != nil && i < maxAttempts-1 {
			t.Fatalf("第 %d 次重试应被接受：%v", i+1, err)
		}
	}
	if err := s.Retry(Item{ID: "c", Title: "t"}, day); err == nil {
		t.Fatalf("超过 %d 次后不应再重试", maxAttempts)
	}
}

func TestQuietStillBlocksRetry(t *testing.T) {
	s, _ := New(10, 23, 7)
	quiet := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC)
	if err := s.Enqueue(Item{ID: "q", Title: "t"}, day); err != nil {
		t.Fatal(err)
	}
	s.Drain(day)
	if err := s.Retry(Item{ID: "q", Title: "t"}, quiet); !errors.Is(err, model.ErrQuiet) {
		t.Fatalf("免打扰时段重试也应被拒，实为 %v", err)
	}
}

func TestRetryWhileStillQueuedIsRejected(t *testing.T) {
	s, _ := New(1, 0, 0)
	if err := s.Enqueue(Item{ID: "a", Title: "t"}, day); err != nil {
		t.Fatal(err)
	}
	if got := s.Drain(day); len(got) != 1 {
		t.Fatalf("首发应发出：%+v", got)
	}
	if err := s.Enqueue(Item{ID: "b", Title: "t"}, day); err != nil {
		t.Fatal(err)
	}
	// b 还在队里（每分钟上限已用完），此时重试会让它发两次。
	if err := s.Retry(Item{ID: "b", Title: "t"}, day); !errors.Is(err, model.ErrDuplicate) {
		t.Fatalf("在队里的消息号不应接受重试，实为 %v", err)
	}
}
