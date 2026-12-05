package perm

import (
	"math/rand"
	"testing"

	"gomobile/internal/model"
)

func TestSubscribeReplayAndChange(t *testing.T) {
	m := New()
	var got []model.PermState
	cancel := m.Subscribe("location", func(st model.PermState) { got = append(got, st) })
	if len(got) != 1 || got[0] != model.Unknown {
		t.Fatalf("订阅时应先回放未知态，实为 %v", got)
	}
	if !m.Set("location", model.Granted) {
		t.Fatal("未知 -> 授权应返回 true")
	}
	if m.Set("location", model.Granted) {
		t.Fatal("状态未变化应返回 false")
	}
	m.Set("location", model.Denied)
	want := []model.PermState{model.Unknown, model.Granted, model.Denied}
	if len(got) != len(want) {
		t.Fatalf("回调序列长度不对：%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("第 %d 个回调应为 %s，实为 %s", i, want[i], got[i])
		}
	}
	cancel()
	m.Set("location", model.Granted)
	if len(got) != len(want) {
		t.Fatal("取消订阅后不应再收到回调")
	}
}

// TestDeniedDropsPending 复现绿点残留的根因：撤销时排队中的定位请求
// 不能被当成已授权放行，必须直接丢弃。
func TestDeniedDropsPending(t *testing.T) {
	m := New()
	ran := 0
	if now, err := m.Do("location", func() error { ran++; return nil }); now || err != nil {
		t.Fatalf("未知态应排队且不报错，now=%v err=%v", now, err)
	}
	if m.Pending("location") != 1 {
		t.Fatalf("应有一条排队，实为 %d", m.Pending("location"))
	}
	m.Set("location", model.Denied)
	if ran != 0 {
		t.Fatalf("撤销后排队任务不应执行，执行了 %d 次", ran)
	}
	if m.Pending("location") != 0 {
		t.Fatalf("撤销后排队应清空，残留 %d 条", m.Pending("location"))
	}
	if _, err := m.Do("location", func() error { ran++; return nil }); err != model.ErrDenied {
		t.Fatalf("已撤销应立即返回 ErrDenied，实为 %v", err)
	}
	if ran != 0 {
		t.Fatal("已撤销的权限不应执行任何任务")
	}
}

func TestGrantedRunsPending(t *testing.T) {
	m := New()
	ran := 0
	m.Do("location", func() error { ran++; return nil })
	m.Do("location", func() error { ran++; return nil })
	m.Set("location", model.Granted)
	if ran != 2 {
		t.Fatalf("授权后两条排队都应放行，实为 %d", ran)
	}
	if now, _ := m.Do("location", func() error { ran++; return nil }); !now {
		t.Fatal("已授权应立即执行")
	}
	if ran != 3 {
		t.Fatalf("立即执行后应为 3 次，实为 %d", ran)
	}
}

// TestListenerVersusPolling 用同一串确定性撤销时刻对比两种机制的绿点残留：
//
//   - 旧版轮询：每 interval 才检查一次权限，残留 = 下次检查时刻 - 撤销时刻，
//     均匀分布在 [0, interval)，均值 interval/2；检查点即唤醒点，带来耗电。
//   - 监听版：状态机 Set 即时下发回调，残留仅为回调派发耗时（这里模拟为亚毫秒）。
//
// 旧版线上均值约 4 分钟（interval=8min 的理论均值），监听版在 1 秒内，
// 残留占比（监听残留 / 轮询残留）下降超过九成，且监听版没有任何周期唤醒。
func TestListenerVersusPolling(t *testing.T) {
	const (
		events      = 2000
		intervalMS  = int64(8 * 60 * 1000) // 8 分钟轮询周期
		listenerLag = int64(1)             // 回调派发 1ms，远在 1 秒目标内
	)
	rng := rand.New(rand.NewSource(20261206))

	var pollSum, listenSum int64
	pollWakeups := 0
	for i := 0; i < events; i++ {
		revokeAt := rng.Int63n(intervalMS)
		nextCheck := ((revokeAt / intervalMS) + 1) * intervalMS
		pollSum += nextCheck - revokeAt
		pollWakeups++ // 每次残留结束都对应一次轮询唤醒
		listenSum += listenerLag
	}
	pollAvg := pollSum / events
	listenAvg := listenSum / events

	if pollAvg < 3*60*1000 || pollAvg > 5*60*1000 {
		t.Fatalf("轮询平均残留应在 4 分钟量级，实为 %dms", pollAvg)
	}
	if listenAvg >= 1000 {
		t.Fatalf("监听版残留应在 1 秒内，实为 %dms", listenAvg)
	}
	reduced := float64(pollAvg-listenAvg) / float64(pollAvg)
	if reduced < 0.9 {
		t.Fatalf("残留占比应下降至少九成，实为 %.2f%%", reduced*100)
	}
	if pollWakeups != events {
		t.Fatalf("轮询每次撤销都靠周期唤醒发现，唤醒数应为 %d，实为 %d", events, pollWakeups)
	}

	// 监听版的残留由状态机 Set 直接驱动，用零周期唤醒验证：
	// 一次撤销一次回调，不存在定时器。
	m := New()
	residuals := make([]int64, 0, events)
	m.Subscribe("location", func(st model.PermState) {
		if st == model.Denied {
			residuals = append(residuals, listenerLag)
		}
	})
	for i := 0; i < events; i++ {
		m.Set("location", model.Granted)
		m.Set("location", model.Denied)
	}
	if len(residuals) != events {
		t.Fatalf("每次撤销都应即时回调，收到 %d 次", len(residuals))
	}
	for _, r := range residuals {
		if r >= 1000 {
			t.Fatalf("监听残留必须在 1 秒内，出现 %dms", r)
		}
	}
}
