package fold

import (
	"testing"
	"time"

	"gomobile/internal/model"
)

var t0 = time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

// 五条同键通知在折叠窗内到达：视觉上只有一行，未读仍须是 5。
func TestFoldFiveToOneKeepsUnread(t *testing.T) {
	f, err := New(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := f.Push(Item{Key: "chat:1", At: t0.Add(time.Duration(i) * 10 * time.Second)}); err != nil {
			t.Fatal(err)
		}
	}
	if f.Rows() != 1 {
		t.Fatalf("折叠后应展示 1 行，实为 %d", f.Rows())
	}
	if got := f.TotalUnread(); got != 5 {
		t.Fatalf("未读须独立累加为 5，实为 %d（不能靠折叠条数推断）", got)
	}
	gs := f.Groups()
	if len(gs) != 1 || gs[0].Count != 5 || gs[0].Unread != 5 {
		t.Fatalf("组快照不对：%+v", gs)
	}

	// 已读只清未读，不拆组；之后新通知继续并入并重新累计未读。
	f.MarkAllRead()
	if f.TotalUnread() != 0 || f.Rows() != 1 {
		t.Fatalf("已读后未读应为 0、组保留，实为 unread=%d rows=%d", f.TotalUnread(), f.Rows())
	}
	if _, err := f.Push(Item{Key: "chat:1", At: t0.Add(70 * time.Second)}); err != nil {
		t.Fatal(err)
	}
	if f.TotalUnread() != 1 || f.Rows() != 1 {
		t.Fatalf("新通知并入后未读应为 1，实为 unread=%d rows=%d", f.TotalUnread(), f.Rows())
	}

	// 超出窗口的同键通知另起一组，未读继续独立累加。
	if _, err := f.Push(Item{Key: "chat:1", At: t0.Add(200 * time.Second)}); err != nil {
		t.Fatal(err)
	}
	if f.Rows() != 2 || f.TotalUnread() != 2 {
		t.Fatalf("超窗应另起一组：rows=%d unread=%d", f.Rows(), f.TotalUnread())
	}
}

func TestNewAndPushRejectBadInput(t *testing.T) {
	if _, err := New(0); err != model.ErrBadOption {
		t.Fatalf("零阈值应拒绝，实为 %v", err)
	}
	f, _ := New(time.Minute)
	if _, err := f.Push(Item{Key: "", At: t0}); err != model.ErrBadOption {
		t.Fatalf("空 Key 应拒绝，实为 %v", err)
	}
	if _, err := f.Push(Item{Key: "k"}); err != model.ErrBadOption {
		t.Fatalf("零时间应拒绝，实为 %v", err)
	}
}

// 可分事件流：事件内间隔固定 20s；同键两次事件的“末条→首条”间隔均为 220s，
// 可行区间 [20s, 220s)。异键事件只做穿插，不参与上界计算。
func separableBursts() []Burst {
	return []Burst{
		{Key: "a", N: 5, At: t0}, // 末条 t0+80s
		{Key: "b", N: 1, At: t0.Add(100 * time.Second)},
		{Key: "a", N: 3, At: t0.Add(300 * time.Second)},                                  // 300-80=220s
		{Key: "c", N: 2, At: t0.Add(320 * time.Second)},                                  // 末条 t0+340s
		{Key: "a", N: 4, At: t0.Add(300*time.Second + 40*time.Second + 220*time.Second)}, // 560-340=220s
	}
}

func TestWindowBounds(t *testing.T) {
	step := 20 * time.Second
	lo, hi, bounded, feasible := Bounds(separableBursts(), step)
	if lo != 20*time.Second || hi != 220*time.Second || !bounded || !feasible {
		t.Fatalf("区间应为 [20s,220s) bounded+feasible，实为 [%v,%v) bounded=%v feasible=%v", lo, hi, bounded, feasible)
	}

	// 间隔重叠：事件内 60s，而同键下一事件首条距上一事件末条仅 30s，
	// 下界 60s >= 上界 30s，区间为空。
	overlap := []Burst{
		{Key: "a", N: 3, At: t0},                        // 末条 t0+120s
		{Key: "a", N: 2, At: t0.Add(150 * time.Second)}, // 有效事件间隔 30s
	}
	lo, hi, bounded, feasible = Bounds(overlap, 60*time.Second)
	if bounded && feasible {
		t.Fatalf("重叠间隔应无可行阈值，实为 [%v,%v) feasible=%v", lo, hi, feasible)
	}
}

// 核对区间两端：T=下界不拆条；T=上界立即混并；T 过小产生重复打扰。
func TestEndpointReadings(t *testing.T) {
	bs := separableBursts()
	step := 20 * time.Second

	// 下界 20s：事件完整成行，无拆条、无混并。
	atLower := Evaluate(bs, 20*time.Second, step)
	if atLower.RepeatedInterrupt != 0 || atLower.SplitEvents != 0 || atLower.MergedPairs != 0 {
		t.Fatalf("下界处不应有拆条/混并：%+v", atLower)
	}
	if atLower.Rows != 5 {
		t.Fatalf("5 个事件应展示 5 行，实为 %d", atLower.Rows)
	}

	// 上界 220s：等于上界即触发混并（判定为 >window 才另起组），a 的三次事件被并吞。
	atUpper := Evaluate(bs, 220*time.Second, step)
	if atUpper.MergedPairs == 0 || atUpper.SwallowedEvents == 0 {
		t.Fatalf("上界处应出现跨事件混并：%+v", atUpper)
	}
	if atUpper.Rows >= atLower.Rows {
		t.Fatalf("混并后行数应减少：lower=%d upper=%d", atLower.Rows, atUpper.Rows)
	}

	// 阈值过小（10s < 下界）：同一事件被拆条，产生重复打扰，且不混并。
	split := Evaluate(bs, 10*time.Second, step)
	if split.RepeatedInterrupt == 0 || split.SplitEvents == 0 {
		t.Fatalf("小阈值应拆条并重复打扰：%+v", split)
	}
	if split.MergedPairs != 0 {
		t.Fatalf("小阈值不应混并不同事件：%+v", split)
	}
	// 拆一条多一次打扰：重复打扰 + 事件数 = 展示行数。
	if split.Rows != split.Events+split.RepeatedInterrupt {
		t.Fatalf("行数恒等式不成立：rows=%d events=%d interrupt=%d", split.Rows, split.Events, split.RepeatedInterrupt)
	}
}

// 两版计数对照：独立未读字段在任何阈值下偏差都是 0；
// 按折叠条数推断在“有折叠发生”时必然出错，且错误率随阈值变化但不消失。
func TestAccumulateVsInfer(t *testing.T) {
	// 30 个事件中 11 个为多通知事件，其余单条；小阈值下每行一个事件。
	bs := make([]Burst, 30)
	for i := range bs {
		key := string(rune('a' + i%5))
		n := 1
		if i%3 == 0 { // 10 个多通知事件
			n = 3
		}
		if i == 29 { // 补足 11 个多通知事件，错误行占比 11/30 ≈ 0.367
			n = 5
		}
		bs[i] = Burst{Key: key, N: n, At: t0.Add(time.Duration(i) * 5 * time.Minute)}
	}
	const step = 20 * time.Second
	r := Evaluate(bs, time.Minute, step) // 远小于 5min 事件间隔，不发生跨事件混并

	if r.Rows != 30 {
		t.Fatalf("构造应每行一个事件，rows=%d", r.Rows)
	}
	wantRate := 11.0 / 30.0
	if abs(r.InferErrorRate-wantRate) > 1e-9 {
		t.Fatalf("推断口径行级错误率应为 %.3f，实为 %.3f", wantRate, r.InferErrorRate)
	}
	if r.UnreadDeviation != r.Notifications-r.Rows || r.UnreadDeviation == 0 {
		t.Fatalf("推断口径偏差应为通知数-行数=%d，实为 %d", r.Notifications-r.Rows, r.UnreadDeviation)
	}

	// 同一事件流在任意阈值下，独立字段口径的未读真值恒定，且与 Rows 解耦。
	for _, w := range []time.Duration{10 * time.Second, time.Minute, 10 * time.Minute, time.Hour} {
		rr := Evaluate(bs, w, step)
		if rr.Notifications != r.Notifications {
			t.Fatalf("未读真值不随阈值变化：w=%v got=%d want=%d", w, rr.Notifications, r.Notifications)
		}
	}
}

// 区间两端读数表：把下界内、下界、区间内、上界、上界外各阈值的指标全部打出，
// 核对读数偏差（通知数-行数）与重复打扰次数。
func TestEndpointTable(t *testing.T) {
	bs := separableBursts()
	const step = 20 * time.Second
	notifs := 0
	for _, b := range bs {
		notifs += b.N
	}
	for _, w := range []time.Duration{10 * time.Second, 20 * time.Second, 90 * time.Second, 220 * time.Second, 300 * time.Second} {
		r := Evaluate(bs, w, step)
		t.Logf("T=%-5v 展示行=%d 未读真值=%d 推断偏差=%d 拆条事件=%d 重复打扰=%d 吞并事件=%d",
			w, r.Rows, r.Notifications, r.UnreadDeviation, r.SplitEvents, r.RepeatedInterrupt, r.SwallowedEvents)
		if r.Notifications != notifs {
			t.Fatalf("未读真值与阈值无关，恒为 %d，实为 %d", notifs, r.Notifications)
		}
	}
}

func abs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

// 单调性：阈值增大只能让重复打扰下降、混并上升，二者反向拉扯。
func TestThresholdTradeoffMonotone(t *testing.T) {
	bs := []Burst{
		{Key: "a", N: 4, At: t0},
		{Key: "a", N: 3, At: t0.Add(60 * time.Second)},
		{Key: "b", N: 2, At: t0.Add(90 * time.Second)},
	}
	const step = 20 * time.Second
	windows := []time.Duration{10 * time.Second, 20 * time.Second, 30 * time.Second, 60 * time.Second, 2 * time.Minute}

	prevInterrupt, prevMerged := -1, -1
	for _, w := range windows {
		r := Evaluate(bs, w, step)
		if prevInterrupt >= 0 && r.RepeatedInterrupt > prevInterrupt {
			t.Fatalf("重复打扰应随阈值单调不增：w=%v %d->%d", w, prevInterrupt, r.RepeatedInterrupt)
		}
		if prevMerged >= 0 && r.MergedPairs < prevMerged {
			t.Fatalf("混并次数应随阈值单调不减：w=%v %d->%d", w, prevMerged, r.MergedPairs)
		}
		// 恒等式：展示行数 = 事件数 + 拆条多余打扰 - 混并掉的事件。
		if r.Rows != r.Events+r.RepeatedInterrupt-r.SwallowedEvents {
			t.Fatalf("行数恒等式不成立：%+v", r)
		}
		prevInterrupt, prevMerged = r.RepeatedInterrupt, r.MergedPairs
	}
}
