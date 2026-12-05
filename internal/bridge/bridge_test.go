package bridge

import (
	"sync"
	"testing"
	"time"

	"gomobile/internal/model"
)

// 反例：回包乱序到达时，按顺序配对把甲的结果给了乙。
func TestOrderPairingMismatchesUnderReordering(t *testing.T) {
	issued := []int{0, 1, 2}
	// 甲(0)、乙(1)、丙(2) 的回包按 2、1、0 到达。
	arrived := []int{2, 1, 0}
	byOrder := PairByOrder(issued, arrived)
	if got := Mismatches(byOrder); got != 2 {
		t.Fatalf("乱序时按序配对应错 2 条（首尾互换），实为 %d：%+v", got, byOrder)
	}
	if r := MismatchRatio(byOrder); r <= 0.6 || r >= 0.67 {
		t.Fatalf("错配占比应为 2/3，实为 %v", r)
	}
	byNum, orphans := PairByNumber(issued, arrived)
	if got := Mismatches(byNum); got != 0 || orphans != 0 {
		t.Fatalf("按号配对应零错配，实为错 %d 孤儿 %d", got, orphans)
	}
}

func TestPairByOrderAllPermutations(t *testing.T) {
	issued := []int{0, 1, 2, 3}
	perms := [][]int{
		{0, 1, 2, 3}, {1, 0, 2, 3}, {3, 2, 1, 0}, {2, 3, 0, 1}, {1, 3, 0, 2},
	}
	for _, arr := range perms {
		p := PairByOrder(issued, arr)
		if Mismatches(p) != 0 && MismatchRatio(p) == 0 {
			t.Fatalf("占比与条数不一致：%+v", p)
		}
		n, _ := PairByNumber(issued, arr)
		if Mismatches(n) != 0 {
			t.Fatalf("按号配对在任何次序下都应零错配：arr=%v", arr)
		}
	}
}

// 端到端：三个并发请求的回包乱序投递，每个请求拿到的必须是自己那份载荷。
func TestCallerMatchesByNumberUnderConcurrency(t *testing.T) {
	c := New(200 * time.Millisecond)
	const n = 3
	type call struct {
		id string
		ch chan model.Reply
	}
	calls := make([]call, 0, n)
	for i := 0; i < n; i++ {
		id, ch := c.Begin()
		calls = append(calls, call{id: id, ch: ch})
	}
	// 按逆序投递回包，每个回包只带自己的号与标签。
	var wg sync.WaitGroup
	for i := n - 1; i >= 0; i-- {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.Deliver(model.Reply{ID: calls[i].id, Payload: calls[i].id})
		}()
	}
	wg.Wait()
	for i, cl := range calls {
		r, err := c.Wait(cl.id, cl.ch)
		if err != nil {
			t.Fatalf("请求 %d 超时：%v", i, err)
		}
		if r.ID != cl.id || r.Payload != cl.id {
			t.Fatalf("请求 %d 拿到别人的回包：id=%s payload=%s", i, r.ID, r.Payload)
		}
	}
	if c.Inflight() != 0 {
		t.Fatalf("结算后在途应为 0，实为 %d", c.Inflight())
	}
}

// 号段：容量 3 时，三个号都被回收窗口占住，第四次取号必须报耗尽。
func TestSegmentExhaustionDuringWindow(t *testing.T) {
	seg := NewSegment(3, 2*time.Second)
	now := time.Time{}
	ids := make([]string, 0, 3)
	serials := make([]int64, 0, 3)
	for i := 0; i < 3; i++ {
		id, serial, err := seg.Begin(now)
		if err != nil {
			t.Fatalf("第 %d 次取号不该失败：%v", i, err)
		}
		ids = append(ids, id)
		serials = append(serials, serial)
	}
	if _, _, err := seg.Begin(now); err != model.ErrExhausted {
		t.Fatalf("号段占满应报耗尽，实为 %v", err)
	}
	for i := range ids {
		if ok := seg.Release(ids[i], serials[i], now); !ok {
			t.Fatalf("结算 %s 应成功", ids[i])
		}
	}
	if held := seg.Held(now); held != 3 {
		t.Fatalf("窗口内应占 3 个号，实为 %d", held)
	}
	// 窗口未到，仍不可取号。
	if _, _, err := seg.Begin(now.Add(time.Second)); err != model.ErrExhausted {
		t.Fatalf("窗口未到应仍耗尽，实为 %v", err)
	}
	// 过了窗口，回收的号可重发。
	if _, _, err := seg.Begin(now.Add(3 * time.Second)); err != nil {
		t.Fatalf("窗口到期后应可取号：%v", err)
	}
	if held := seg.Held(now.Add(3 * time.Second)); held != 1 {
		t.Fatalf("到期后旧号释放、新号占用，应占 1 个，实为 %d", held)
	}
}

// 回收过早：迟到的旧回包会被号段重发后的新请求认领，错配再现。
func TestEarlyRecycleMismatches(t *testing.T) {
	seg := NewSegment(1, 0) // 窗口为零、容量为一：立即回收并重发
	now := time.Time{}
	oldID, oldSerial, err := seg.Begin(now)
	if err != nil {
		t.Fatal(err)
	}
	if ok := seg.Release(oldID, oldSerial, now); !ok {
		t.Fatal("结算应成功")
	}
	newID, newSerial, err := seg.Begin(now) // 同一个号被重发
	if err != nil {
		t.Fatal(err)
	}
	if newID != oldID {
		t.Fatalf("窗口为零时号应被立刻重发，旧 %s 新 %s", oldID, newID)
	}
	// 迟到的旧回包此时按号落到了新请求手里。
	serial, ok := seg.Deliver(newID, now)
	if !ok || serial != newSerial {
		t.Fatalf("迟到回包被新请求认领：serial=%d want %d", serial, newSerial)
	}
}

// 回收不早：窗口内的旧回包找不到在途请求，被丢弃而不是改配。
func TestLateReplyDroppedInsideWindow(t *testing.T) {
	seg := NewSegment(2, 5*time.Second)
	now := time.Time{}
	id, serial, _ := seg.Begin(now)
	seg.Release(id, serial, now)
	seg.Begin(now) // 别的号（容量 2）
	if _, ok := seg.Deliver(id, now); ok {
		t.Fatal("已结算号的迟到回包应被丢弃，不应匹配到任何在途请求")
	}
}

func TestCallerDeliverUnknownID(t *testing.T) {
	c := New(50 * time.Millisecond)
	if c.Deliver(model.Reply{ID: "m999"}) {
		t.Fatal("未知号不应投递成功")
	}
}
