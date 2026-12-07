package api

import (
	"testing"
	"time"

	"gomobile/internal/telemetry"
)

// 端到端：排程 -> 发送 -> 到达 -> 点击，全程按消息号对上。
func TestNotifyTelemetryEndToEnd(t *testing.T) {
	d := newDev(t)
	tel := telemetry.New(64)
	d.Tel = tel
	d.Notify.SetRecorder(tel)
	defer tel.Close()

	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for _, id := range []string{"m0", "m1", "m2"} {
		if err := d.ScheduleMsg(id, "tip", base); err != nil {
			t.Fatal(err)
		}
	}
	sent := d.DrainNotifications(base)
	if len(sent) != 3 {
		t.Fatalf("应发出三条，实为 %d", len(sent))
	}
	if sent[0].ID != "m0" || sent[0].Attempt != 1 {
		t.Fatalf("发送顺序或尝试序号不对：%+v", sent[0])
	}

	d.MarkDelivered("m0", base.Add(time.Second))
	d.MarkDelivered("m1", base.Add(time.Second))
	d.MarkDelivered("m2", base.Add(time.Second))
	d.MarkClicked("m0", base.Add(2*time.Second))
	d.MarkDelivered("nope", base.Add(2*time.Second)) // 凭空到达：应记成无法归因

	tel.Flush()
	rep := tel.Snapshot()

	if rep.Dispatched != 3 || rep.Delivered != 4 || rep.Clicked != 1 {
		t.Fatalf("各段计数不对：%+v", rep)
	}
	if rep.Inbound != 4 || rep.Orphan != 1 {
		t.Fatalf("归因分母/孤儿不对：inbound=%d orphan=%d", rep.Inbound, rep.Orphan)
	}
	if got := rep.AttributionCoverage(); got != 0.75 {
		t.Fatalf("归因覆盖率应为 3/4，实为 %.3f", got)
	}
	if rep.DeliveryRate() != 1 {
		t.Fatalf("发送过的三条都到达，送达率应为 1，实为 %.3f", rep.DeliveryRate())
	}
}

// 重试沿用同一消息号：只记一次发送、一次到达，但尝试序号递增。
func TestNotifyTelemetryRetrySameID(t *testing.T) {
	d := newDev(t)
	tel := telemetry.New(64)
	d.Tel = tel
	d.Notify.SetRecorder(tel)
	defer tel.Close()

	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	if err := d.ScheduleMsg("r1", "tip", base); err != nil {
		t.Fatal(err)
	}
	d.DrainNotifications(base)
	d.MarkFailed("r1", base)
	if err := d.RetryNotification("r1", "tip", base); err != nil {
		t.Fatalf("重试应被接受：%v", err)
	}
	if err := d.ScheduleMsg("r1", "tip", base); err == nil {
		t.Fatal("同一消息号不应能再次排程，否则一条会记两次")
	}
	sent := d.DrainNotifications(base.Add(10 * time.Second))
	if len(sent) != 1 || sent[0].Attempt != 2 {
		t.Fatalf("重试应识别为第 2 次尝试：%+v", sent)
	}
	d.MarkDelivered("r1", base.Add(11*time.Second))

	tel.Flush()
	rep := tel.Snapshot()
	if rep.Dispatched != 1 || rep.Delivered != 1 || rep.Failed != 1 {
		t.Fatalf("重试不应重复计数：%+v", rep)
	}
	if rep.Inbound != 1 || rep.Orphan != 0 || rep.DeliveryComplete != 1 {
		t.Fatalf("同号重试仍是一条完整链路：%+v", rep)
	}
	if rep.Retried != 1 || rep.Attempts != 2 {
		t.Fatalf("重试识别不对：retried=%d attempts=%d", rep.Retried, rep.Attempts)
	}
}

// 没挂埋点器时发送照常工作，不能因为观测拖慢或阻断主链路。
func TestNotifyWorksWithoutRecorder(t *testing.T) {
	d := newDev(t)
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		if err := d.Schedule("tip", base); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(d.DrainNotifications(base)); got != 3 {
		t.Fatalf("未挂埋点时应正常发送，实为 %d", got)
	}
	d.MarkDelivered("x", base) // 无埋点器时是空操作
}

// 消息号缺省时自动生成，且不重复。
func TestScheduleAssignsStableID(t *testing.T) {
	d := newDev(t)
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		if err := d.Schedule("tip", base); err != nil {
			t.Fatal(err)
		}
	}
	ids := map[string]bool{}
	for _, s := range d.DrainNotifications(base) {
		if s.ID == "" || ids[s.ID] {
			t.Fatalf("消息号缺失或重复：%+v", s)
		}
		ids[s.ID] = true
	}
}
