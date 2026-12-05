package bridge

import (
	"testing"
	"time"
)

func TestWindowLowerIsRTTSpread(t *testing.T) {
	w := Window{Capacity: 1024, PeakRate: 100, RTMin: 20 * time.Millisecond, RTMax: 120 * time.Millisecond}
	if got := w.Lower(); got != 100*time.Millisecond {
		t.Fatalf("下界应为 RTMax−RTMin=100ms，实为 %v", got)
	}
	// 时延无差时下界为零：不会提前回收。
	z := w
	z.RTMax = z.RTMin
	if got := z.Lower(); got != 0 {
		t.Fatalf("时延无差下界应为 0，实为 %v", got)
	}
}

func TestWindowUpperIsCapacityOverRate(t *testing.T) {
	w := Window{Capacity: 1024, PeakRate: 100}
	hi, ok := w.Upper()
	if !ok {
		t.Fatal("容量与速率都合法时应给出上界")
	}
	if want := 10240 * time.Millisecond; hi != want {
		t.Fatalf("上界应为 C/r=10.24s，实为 %v want %v", hi, want)
	}
	if _, ok := (Window{Capacity: 0, PeakRate: 100}).Upper(); ok {
		t.Fatal("容量为零不应给出上界")
	}
	if _, ok := (Window{Capacity: 1024, PeakRate: 0}).Upper(); ok {
		t.Fatal("速率为零不应给出上界")
	}
}

func TestWindowFeasibleAndEmpty(t *testing.T) {
	okW := Window{Capacity: 4096, PeakRate: 100, RTMin: 10 * time.Millisecond, RTMax: 200 * time.Millisecond}
	if !okW.Feasible() {
		t.Fatalf("下界 190ms ≤ 上界 40.96s，区间应非空")
	}
	w, ok := okW.Clamp()
	if !ok || w < okW.Lower() {
		t.Fatalf("取点应在区间内：%v ok=%v", w, ok)
	}

	// 号段小、速率高、时延差大：下界超过上界，区间为空。
	bad := Window{Capacity: 8, PeakRate: 1000, RTMin: 1 * time.Millisecond, RTMax: 90 * time.Millisecond}
	if bad.Feasible() {
		t.Fatalf("下界 89ms 超过上界 8ms，区间应为空")
	}
	if _, ok := bad.Clamp(); ok {
		t.Fatal("空区间不应给出取点")
	}
}

// 穷举一组配置，核对“可行 ⇔ Lower ≤ Upper”，并把取点代入两端。
func TestWindowIntervalBoundary(t *testing.T) {
	cases := []struct {
		cap  int
		rate float64
		lo   time.Duration
		hi   time.Duration
		ok   bool
	}{
		{1024, 100, 10 * time.Millisecond, 90 * time.Millisecond, true},
		{32, 200, 5 * time.Millisecond, 300 * time.Millisecond, false},
		{2048, 50, 0, 150 * time.Millisecond, true},
		{16, 500, 10 * time.Millisecond, 20 * time.Millisecond, true},
		{100000, 10, 50 * time.Millisecond, 250 * time.Millisecond, true},
	}
	for i, c := range cases {
		w := Window{Capacity: c.cap, PeakRate: c.rate, RTMin: c.lo, RTMax: c.hi}
		upper, uok := w.Upper()
		lower := w.Lower()
		feasible := uok && lower <= upper
		if feasible != c.ok {
			t.Fatalf("case %d: cap=%d rate=%v lower=%v upper=%v 期望可行=%v 实为 %v",
				i, c.cap, c.rate, lower, upper, c.ok, feasible)
		}
		if c.ok {
			pick, ok := w.Clamp()
			if !ok || pick < lower || pick > upper {
				t.Fatalf("case %d: 取点 %v 不在 [%v,%v]", i, pick, lower, upper)
			}
		}
	}
}

// 端到端：窗口取得下界以下（回收过早）时，迟到的回包会落到重发的新请求上；
// 窗口取在区间内时，同一场景下迟到回包被丢弃，绝不改配。
func TestRecycleWindowEndToEnd(t *testing.T) {
	// 回收过早：窗口零、容量一，号被立刻重发。
	early := NewSegment(1, 0)
	now := time.Time{}
	id1, s1, _ := early.Begin(now)
	early.Release(id1, s1, now)
	id2, s2, err := early.Begin(now)
	if err != nil {
		t.Fatalf("零窗口应立即重发：%v", err)
	}
	serial, ok := early.Deliver(id1, now) // 迟到的旧回包
	if !ok || serial != s2 {
		t.Fatalf("过早回收：迟到回包应被新请求认领，serial=%d want %d", serial, s2)
	}
	_ = id2

	// 窗口取在可行区间内：容量 4、窗口 1s。号结算后 1s 内不重发，
	// 此间迟到的旧回包找不到在途请求，被丢弃。
	inRange := NewSegment(4, time.Second)
	at := time.Time{}
	aID, aSerial, err := inRange.Begin(at)
	if err != nil {
		t.Fatal(err)
	}
	if ok := inRange.Release(aID, aSerial, at); !ok {
		t.Fatal("结算应成功")
	}
	// 再取三个号，占满余量但不碰到 aID 的号。
	for i := 0; i < 3; i++ {
		if _, _, err := inRange.Begin(at.Add(500 * time.Millisecond)); err != nil {
			t.Fatalf("容量足够，第 %d 次取号不该失败：%v", i, err)
		}
	}
	if _, ok := inRange.Deliver(aID, at.Add(500*time.Millisecond)); ok {
		t.Fatal("窗口内旧号已结算，迟到回包应被丢弃")
	}
}

// 含时延差的可行区间：下界由 RTMax−RTMin、上界由 C/r 给出，取点应两向都可满足。
func TestWindowCoversObservedRTTSpread(t *testing.T) {
	w := Window{Capacity: 2048, PeakRate: 200, RTMin: 15 * time.Millisecond, RTMax: 65 * time.Millisecond}
	lo := w.Lower() // 50ms
	hi, _ := w.Upper()
	if lo != 50*time.Millisecond {
		t.Fatalf("下界应为 50ms，实为 %v", lo)
	}
	if want := 10240 * time.Millisecond; hi != want {
		t.Fatalf("上界应为 10.24s，实为 %v", hi)
	}
	// 区间内的窗口足够让最慢回包归位，又不会在峰值下耗号。
	pick, ok := w.Clamp()
	if !ok || pick > hi {
		t.Fatalf("取点非法：%v", pick)
	}
	// 峰值下窗口内占用号数 ≤ 容量（上界的定义）。
	held := float64(pick.Seconds()) * w.PeakRate
	if held > float64(w.Capacity) {
		t.Fatalf("窗口内占用 %.0f 超过容量 %d", held, w.Capacity)
	}
}
