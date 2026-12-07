package readsync

import (
	"testing"
)

// TestExperimentTwoVersions 跑“同步 vs 不同步”完整对照，并核对所有结论。
// 这是题目要求的“摊开两版 + 核对差值”的可执行校验：make test 会真实运行。
func TestExperimentTwoVersions(t *testing.T) {
	r := RunExperiment()

	if !r.AllPass {
		for _, c := range r.Checks {
			if !c.OK {
				t.Errorf("未通过的核对：%s — %s", c.Name, c.Detail)
			}
		}
		t.Fatal("实验存在未通过项")
	}

	// 标定：同一批 1000 次阅读动作里 310 次跨设备重复，重复占比恰为 31%。
	if got := r.NoSync.RepeatReadRate; got != 0.31 {
		t.Fatalf("不同步版重复阅读占比应为 0.31，实为 %.4f（%d/%d）",
			got, r.NoSync.RepeatReads, r.NoSync.RawClicks)
	}
	if r.NoSync.RepeatReads != 310 || r.NoSync.RawClicks != 1000 {
		t.Fatalf("不同步版计数异常：repeat=%d clicks=%d", r.NoSync.RepeatReads, r.NoSync.RawClicks)
	}

	// 同步版：同一批手势仍发生，但 310 次跨设备重复阅读全部被幂等吸收。
	if r.Sync.RepeatReads != 0 {
		t.Fatalf("同步版不应再有跨设备重复阅读，实为 %d", r.Sync.RepeatReads)
	}
	if r.Sync.DuplicateClicks != 310 {
		t.Fatalf("应有 310 次重复点击命中本机已读，实为 %d", r.Sync.DuplicateClicks)
	}
	if r.Sync.RawClicks != 1000 {
		t.Fatalf("两版必须是同一批轨迹：rawClicks=%d", r.Sync.RawClicks)
	}
	if r.Sync.SyncErrors != 0 {
		t.Fatalf("主对照同步不应有错误：%d", r.Sync.SyncErrors)
	}
	if r.Recon.DeltaRepeatReads != 310 {
		t.Fatalf("重复点击差值应为 310，实为 %d", r.Recon.DeltaRepeatReads)
	}

	// 拉取耗时是实测采样（注入 8~11ms 延迟），重复点击是本机微基准。
	if r.Latency.PullP50MS < 5 || r.Latency.PullP95MS < r.Latency.PullP50MS {
		t.Fatalf("拉取延迟采样异常：%+v", r.Latency)
	}
	if r.DupClick.DupClickNsOp <= 0 || r.DupClick.DupClickNsOp > 1_000_000 {
		t.Fatalf("重复点击单次耗时异常：%.0f ns", r.DupClick.DupClickNsOp)
	}
	if !r.Recon.CheckLatencyGap || r.Recon.LatencyGapRatio < 1000 {
		t.Fatalf("重复点击与拉取耗时差值核对失败：ratio=%.0f gap=%.2fms",
			r.Recon.LatencyGapRatio, r.Recon.LatencyGapMS)
	}
	if r.Recon.NetSavingMS <= 0 {
		t.Fatalf("同步净收益应为正：%+v", r.Recon)
	}

	// 四个保障场景都必须通过。
	if len(r.Scenarios) != 4 {
		t.Fatalf("应有 4 个保障场景，实为 %d", len(r.Scenarios))
	}
	for _, sc := range r.Scenarios {
		if !sc.OK {
			t.Errorf("场景未通过：%s — %s", sc.Name, sc.Detail)
			for _, c := range sc.Checks {
				if !c.OK {
					t.Errorf("  - %s: %s", c.Name, c.Detail)
				}
			}
		}
	}
}

// TestBuildTraceDeterministic 保证轨迹构造可复现（实验数字稳定）。
func TestBuildTraceDeterministic(t *testing.T) {
	a := BuildTrace()
	b := BuildTrace()
	if len(a.Events) != len(b.Events) {
		t.Fatalf("轨迹长度不确定：%d vs %d", len(a.Events), len(b.Events))
	}
	for i := range a.Events {
		if a.Events[i] != b.Events[i] {
			t.Fatalf("轨迹第 %d 个事件不确定：%+v vs %+v", i, a.Events[i], b.Events[i])
		}
	}
}
