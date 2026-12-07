package telemetry

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRequiredStageSets(t *testing.T) {
	wantDeliver := []Stage{Dispatched, Delivered}
	wantAttr := []Stage{Dispatched, Delivered, Clicked}
	if len(RequiredDeliveryStages) != len(wantDeliver) || len(RequiredAttributionStages) != len(wantAttr) {
		t.Fatalf("必需段集合不对：%v %v", RequiredDeliveryStages, RequiredAttributionStages)
	}
	for i, s := range wantDeliver {
		if RequiredDeliveryStages[i] != s {
			t.Fatalf("送达必需段缺 %s", s)
		}
	}
	for i, s := range wantAttr {
		if RequiredAttributionStages[i] != s {
			t.Fatalf("归因必需段缺 %s", s)
		}
	}
}

func record(t *testing.T, r *Recorder, id string, st Stage, at int64, attempt int) {
	t.Helper()
	if !r.Record(Event{MsgID: id, Stage: st, AtMS: at, Attempt: attempt}) {
		t.Fatalf("事件被拒：%s %s", id, st)
	}
}

func TestFullChainIsAttributable(t *testing.T) {
	r := New(1024)
	for i := 0; i < 100; i++ {
		id := fmt.Sprintf("msg-%d", i)
		record(t, r, id, Dispatched, 1, 1)
		record(t, r, id, Delivered, 2, 1)
		record(t, r, id, Clicked, 3, 1)
	}
	r.Flush()
	rep := r.Snapshot()

	if rep.Dispatched != 100 || rep.Delivered != 100 || rep.Clicked != 100 {
		t.Fatalf("各段计数不对：%+v", rep)
	}
	if rep.Orphan != 0 || rep.Broken != 0 {
		t.Fatalf("完整链路不应断链：%+v", rep)
	}
	if rep.AttributionCoverage() != 1 || rep.DeliveryRate() != 1 || rep.ClickRate() != 1 {
		t.Fatalf("覆盖率应为 1：attr=%v delivery=%v click=%v",
			rep.AttributionCoverage(), rep.DeliveryRate(), rep.ClickRate())
	}
}

func TestMissingDeliveredBreaksChain(t *testing.T) {
	r := New(16)
	record(t, r, "a", Dispatched, 1, 1)
	record(t, r, "a", Clicked, 2, 1)
	r.Flush()
	rep := r.Snapshot()

	if rep.AttributionCoverage() != 1 {
		t.Fatalf("能对上发送记录时归因应成立：%v", rep.AttributionCoverage())
	}
	if rep.DeliveryComplete != 0 || rep.ChainComplete != 0 {
		t.Fatalf("缺送达段不应算完整链路：%+v", rep)
	}
	if rep.Broken != 1 {
		t.Fatalf("缺一段应计入断链，实为 %d", rep.Broken)
	}
	if rep.DeliveryRate() != 0 {
		t.Fatalf("送达率应为 0，实为 %v", rep.DeliveryRate())
	}
}

func TestClickOnlyCannotAttribute(t *testing.T) {
	r := New(16)
	for i := 0; i < 10; i++ {
		record(t, r, fmt.Sprintf("c-%d", i), Clicked, 1, 1)
	}
	r.Flush()
	rep := r.Snapshot()

	if rep.Inbound != 10 || rep.Orphan != 10 {
		t.Fatalf("只埋点击应全部无法归因：%+v", rep)
	}
	if rep.AttributionCoverage() != 0 {
		t.Fatalf("只埋点击时归因率应为 0，实为 %v", rep.AttributionCoverage())
	}
}

func TestRetrySameMsgIDNotDoubleCounted(t *testing.T) {
	r := New(16)
	record(t, r, "m1", Failed, 1, 1)     // 第一次尝试失败
	record(t, r, "m1", Dispatched, 2, 2) // 重试
	record(t, r, "m1", Delivered, 3, 2)
	record(t, r, "m1", Dispatched, 4, 2) // 重复回调
	record(t, r, "m1", Delivered, 5, 2)  // 重复回调
	record(t, r, "m1", Clicked, 6, 2)
	r.Flush()
	rep := r.Snapshot()

	if rep.Dispatched != 1 || rep.Delivered != 1 || rep.Failed != 1 {
		t.Fatalf("重试不应把同一段记两次：%+v", rep)
	}
	if rep.Events != 4 || rep.Duplicates != 2 {
		t.Fatalf("上报量与去重计数不对：events=%d dup=%d", rep.Events, rep.Duplicates)
	}
	if rep.Attempts != 2 || rep.Retried != 1 {
		t.Fatalf("尝试序号识别不对：attempts=%d retried=%d", rep.Attempts, rep.Retried)
	}
	if rep.ChainComplete != 1 || rep.Inbound != 1 {
		t.Fatalf("同号重试应仍算一条完整链路：%+v", rep)
	}
}

func TestRecordIsNonBlockingWhenBufferFull(t *testing.T) {
	r := New(1)
	// 占住聚合器的锁，后台协程只能收走一条事件后卡在 apply。
	r.mu.Lock()
	start := time.Now()
	accepted, dropped := 0, 0
	for i := 0; i < 100; i++ {
		if r.Record(Event{MsgID: fmt.Sprintf("x-%d", i), Stage: Delivered}) {
			accepted++
		} else {
			dropped++
		}
	}
	elapsed := time.Since(start)
	r.mu.Unlock()
	r.Flush()

	if elapsed > time.Second {
		t.Fatalf("缓冲满时 Record 阻塞了 %v", elapsed)
	}
	if dropped < 90 {
		t.Fatalf("缓冲满时应丢弃并计数，accepted=%d dropped=%d", accepted, dropped)
	}
	if r.Snapshot().Dropped != dropped {
		t.Fatalf("丢弃计数未落到快照：%d != %d", r.Snapshot().Dropped, dropped)
	}
}

func TestBadInputRejectedAndCloseIdempotent(t *testing.T) {
	r := New(8)
	if r.Record(Event{MsgID: "", Stage: Dispatched}) {
		t.Fatal("空消息号应被拒")
	}
	if r.Record(Event{MsgID: "a", Stage: 99}) {
		t.Fatal("非法环节应被拒")
	}
	r.Close()
	r.Close()
	if r.Record(Event{MsgID: "a", Stage: Dispatched}) {
		t.Fatal("关闭后应被拒")
	}
	if got := r.Snapshot().Rejected; got < 3 {
		t.Fatalf("拒绝计数应为 3，实为 %d", got)
	}
}

func TestConcurrentRecordKeepsOneEventPerSegment(t *testing.T) {
	r := New(1024)
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprintf("p-%d", i)
			r.Record(Event{MsgID: id, Stage: Dispatched})
			r.Record(Event{MsgID: id, Stage: Delivered})
			r.Record(Event{MsgID: id, Stage: Clicked})
		}(i)
	}
	wg.Wait()
	r.Flush()
	rep := r.Snapshot()

	if rep.UniqueMsgs != 100 || rep.Events != 300 {
		t.Fatalf("并发上报聚合不对：%+v", rep)
	}
	if rep.ChainComplete != 100 || rep.AttributionCoverage() != 1 {
		t.Fatalf("并发下链路应完整且可归因：%+v", rep)
	}
	if rep.Dropped != 0 {
		t.Fatalf("缓冲足够时不应丢弃，实为 %d", rep.Dropped)
	}
}

func TestCompare46PercentScenario(t *testing.T) {
	// 一百条有到达/点击证据的消息：只埋点击时能对上发送记录的 54 条，
	// 其余 46 条无法归因；补齐全链路后 100 条都能对上。
	baseline := View{Name: "click-only", Inbound: 100, Matched: 54, Events: 100}
	full := View{Name: "full-chain", Inbound: 100, Matched: 100, Events: 300}

	if got := baseline.Coverage(); got < 0.54 || got > 0.541 {
		t.Fatalf("基线覆盖率应为 54%%，实为 %.3f", got)
	}
	d := CompareVersions(baseline, full)
	if d.GainPP < 45.9 || d.GainPP > 46.1 {
		t.Fatalf("覆盖率应提升 46 个百分点，实为 %.2f", d.GainPP)
	}
	if d.ResidualGapPP != 0 {
		t.Fatalf("补齐后不应还有归因缺口，实为 %.2f", d.ResidualGapPP)
	}
	if d.EventDelta != 200 || d.VolumeRatio != 3 {
		t.Fatalf("上报量差值不对：delta=%d ratio=%.2f", d.EventDelta, d.VolumeRatio)
	}
}

func TestSnapshotWithoutFlushIsRaceFree(t *testing.T) {
	r := New(256)
	var produced atomic.Int64
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 1000; i++ {
			r.Record(Event{MsgID: fmt.Sprintf("s-%d", i), Stage: Delivered})
			produced.Add(1)
		}
	}()
	// 并发取快照不应 panic / 数据竞争（go test -race 覆盖）。
	for i := 0; i < 100; i++ {
		_ = r.Snapshot()
	}
	<-done
	r.Flush()
}

func TestMissingSegments(t *testing.T) {
	got := Segments{}
	if miss := got.Missing(nil); len(miss) != 2 || miss[0] != Dispatched || miss[1] != Delivered {
		t.Fatalf("空链路应缺发送与到达：%v", miss)
	}
	got[Dispatched] = Event{}
	if miss := got.Missing(nil); len(miss) != 1 || miss[0] != Delivered {
		t.Fatalf("只有发送时应缺到达：%v", miss)
	}
	got[Delivered] = Event{}
	if miss := got.Missing(nil); len(miss) != 0 {
		t.Fatalf("两段齐全不应缺段：%v", miss)
	}
	if miss := got.Missing(RequiredAttributionStages); len(miss) != 1 || miss[0] != Clicked {
		t.Fatalf("归因口径应缺点击：%v", miss)
	}
}

func TestUnattributedRate(t *testing.T) {
	r := New(1024)
	for i := 0; i < 100; i++ {
		id := fmt.Sprintf("u-%d", i)
		r.Record(Event{MsgID: id, Stage: Dispatched})
		r.Record(Event{MsgID: id, Stage: Delivered})
	}
	// 点击侧有记录、发送侧缺失的 46 条。
	for i := 0; i < 46; i++ {
		r.Record(Event{MsgID: fmt.Sprintf("orphan-%d", i), Stage: Clicked})
	}
	r.Flush()
	rep := r.Snapshot()
	if rep.Inbound != 146 || rep.Orphan != 46 {
		t.Fatalf("分母/孤儿不对：%+v", rep)
	}
	if got := rep.UnattributedRate(); got < 0.315 || got > 0.316 {
		t.Fatalf("无法归因占比应约 31.5%%，实为 %.3f", got)
	}
	if got := rep.AttributionCoverage(); got < 0.684 || got > 0.685 {
		t.Fatalf("归因覆盖率应约 68.5%%，实为 %.3f", got)
	}
}
