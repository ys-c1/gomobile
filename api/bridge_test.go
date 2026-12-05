package api

import (
	"errors"
	"sync"
	"testing"
	"time"

	"gomobile/internal/model"
)

// 三个并发调用：回包按逆序到达，每个调用必须拿到自己的载荷。
func TestConcurrentCallsMatchByNumber(t *testing.T) {
	d := newDev(t)
	const n = 3
	type result struct {
		payload string
		err     error
	}
	// 先登记三次请求，再按逆序投递各自回包，最后并发等待。
	ids := make([]string, n)
	chs := make([]chan model.Reply, n)
	for i := 0; i < n; i++ {
		ids[i], chs[i] = d.Bridge.Begin()
	}
	for i := n - 1; i >= 0; i-- {
		if !d.Bridge.Deliver(model.Reply{ID: ids[i], Payload: ids[i]}) {
			t.Fatalf("在途号 %s 应可投递", ids[i])
		}
	}
	out := make([]result, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := d.Bridge.Wait(ids[i], chs[i])
			out[i] = result{payload: r.Payload, err: err}
		}()
	}
	wg.Wait()
	for i, o := range out {
		if o.err != nil {
			t.Fatalf("请求 %d 出错：%v", i, o.err)
		}
		if o.payload != ids[i] {
			t.Fatalf("请求 %d 拿到别人的回包：payload=%s want=%s", i, o.payload, ids[i])
		}
	}
}

// 定长号段耗尽时，BeginE 报 ErrExhausted，不会无限膨胀号池。
func TestBridgeSegmentExhausted(t *testing.T) {
	d, err := New(Options{BridgeTimeoutMS: 800, BridgeCapacity: 2, BridgeWindowMS: 60000,
		NotifyPerMin: 4, QuietFrom: 23, QuietTo: 7, MinIntervalMS: 1000, MinDistanceM: 10, MinAccuracyM: 50})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = d.Bridge.Begin()
	_, _ = d.Bridge.Begin()
	if _, _, err := d.Bridge.BeginE(); !errors.Is(err, ErrExhausted) {
		t.Fatalf("容量 2 已被在途占满，第三次取号应报耗尽，实为 %v", err)
	}
}

// 超时结算的号进入回收窗口，窗口内不会被重发；过了窗口可重发。
func TestBridgeTimeoutRecyclesAfterWindow(t *testing.T) {
	d, err := New(Options{BridgeTimeoutMS: 5, BridgeCapacity: 1, BridgeWindowMS: 40,
		NotifyPerMin: 4, QuietFrom: 23, QuietTo: 7, MinIntervalMS: 1000, MinDistanceM: 10, MinAccuracyM: 50})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Call("x", "", nil); !errors.Is(err, model.ErrTimeout) {
		t.Fatalf("无回包应超时，实为 %v", err)
	}
	// 窗口是 40ms；紧接着再调一次应仍耗尽（号还在窗口里）。
	if _, err := d.Call("x", "", nil); !errors.Is(err, ErrExhausted) {
		t.Fatalf("窗口内号未回收，第二次应报耗尽，实为 %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if _, err := d.Call("y", "", func(id string) model.Reply {
		return model.Reply{ID: id, Payload: "ok"}
	}); err != nil {
		t.Fatalf("窗口过后应能复用号：%v", err)
	}
}

// 窗口可行区间：样例参数下界 50ms、上界 10.24s；区间为空时必须能被识别。
func TestWindowFeasibility(t *testing.T) {
	w := Window{Capacity: 2048, PeakRate: 200,
		RTMin: 15 * time.Millisecond, RTMax: 65 * time.Millisecond}
	if !w.Feasible() {
		t.Fatal("该配置区间应非空")
	}
	if w.Lower() != 50*time.Millisecond {
		t.Fatalf("下界应为最大往返时延差 50ms，实为 %v", w.Lower())
	}
	hi, _ := w.Upper()
	if hi != 10240*time.Millisecond {
		t.Fatalf("上界应为 C/r=10.24s，实为 %v", hi)
	}
	bad := Window{Capacity: 8, PeakRate: 1000,
		RTMin: 1 * time.Millisecond, RTMax: 90 * time.Millisecond}
	if bad.Feasible() {
		t.Fatal("下界超过上界时区间应为空")
	}
}
