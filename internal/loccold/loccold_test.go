package loccold

import (
	"math"
	"testing"

	"gomobile/internal/model"
)

func TestLegacyTTLRejectsIncidentCache(t *testing.T) {
	p := DefaultPolicy() // MaxAge = 30min
	d := p.Admit(IncidentCacheAgeMS)
	if d.Accept {
		t.Fatalf("事故缓存 age=%d 超过旧 TTL=%d，应被丢弃，实际命中: %s",
			IncidentCacheAgeMS, p.MaxAgeMS, d)
	}
	if d.Reason != ReasonAgeTooOld {
		t.Fatalf("裁决原因应为 %s，实为 %s", ReasonAgeTooOld, d.Reason)
	}
	if got := d.AgeMS / 1000; got != 1920 {
		t.Fatalf("事故缓存年龄应为 1920s，实为 %d", got)
	}
	// 边界：恰好 30 分钟应放行（左闭）。
	if bd := p.Admit(LegacyMaxAgeMS); !bd.Accept {
		t.Fatalf("恰好等于 TTL 的缓存应放行: %s", bd)
	}
	// 差一秒就超线。
	if over := p.Admit(LegacyMaxAgeMS + 1000); over.Accept {
		t.Fatal("TTL+1s 的缓存应被丢弃")
	}
}

func TestErrorBudgetAdmissionAndUpperBound(t *testing.T) {
	p := DefaultPolicy()
	hi := p.AgeUpperBoundMS()
	// (600-50)/0.25 = 2200s
	if hi != 2_200_000 {
		t.Fatalf("误差预算反解 T_hi 应为 2200000ms，实为 %d", hi)
	}
	inc := p.AdmitByBudget(IncidentCacheAgeMS)
	if !inc.Accept {
		t.Fatalf("事故缓存 p95 误差 %.0fm <= 预算 %.0fm，误差预算策略应接受: %s",
			inc.EstErrP95M, p.ErrBudgetM, inc)
	}
	if want := 50 + 0.25*1920; math.Abs(inc.EstErrP95M-want) > 1e-9 {
		t.Fatalf("事故缓存误差包络应为 %.1f，实为 %.1f", want, inc.EstErrP95M)
	}
	if inc.EstErrP95M > p.ErrBudgetM {
		t.Fatalf("事故误差 %.0f 超出预算", inc.EstErrP95M)
	}
	tooOld := p.AdmitByBudget(2_400_000) // 40min -> 650m
	if tooOld.Accept || tooOld.Reason != ReasonErrorBudget {
		t.Fatalf("40 分钟缓存误差 650m 超预算应拒绝: %s", tooOld)
	}
}

func TestCacheLookupAge(t *testing.T) {
	c := &Cache{}
	if _, _, ok := c.Lookup(1000); ok {
		t.Fatal("空缓存 Lookup 应返回 ok=false")
	}
	c.Put(model.Fix{Lat: 31.2, Lon: 121.5, AccuracyM: 10, AtMS: 0}, 0)
	f, age, ok := c.Lookup(1920_000)
	if !ok || age != 1920_000 {
		t.Fatalf("缓存年龄应为 1920000ms，ok=%v age=%d", ok, age)
	}
	if f.Lat != 31.2 || f.Lon != 121.5 {
		t.Fatalf("缓存点坐标丢失: %+v", f)
	}
}

func TestSweepMonotonicAndWindow(t *testing.T) {
	p := DefaultPolicy()
	sessions := SimulateCohort(20261206, 4000, DefaultAgeMixture(), DefaultTimingModel())
	curve := Sweep(sessions, SweepCaps(), p)
	if len(curve) != len(SweepCaps()) {
		t.Fatalf("扫描点数不符: %d", len(curve))
	}
	for i := 1; i < len(curve); i++ {
		a, b := curve[i-1], curve[i]
		if b.HitRate+1e-12 < a.HitRate {
			t.Fatalf("命中率应随 cap 单调不减: cap=%d %.3f -> cap=%d %.3f",
				a.CapMS, a.HitRate, b.CapMS, b.HitRate)
		}
		if b.MeanLatencyS > a.MeanLatencyS+1e-9 {
			t.Fatalf("平均首屏耗时应随 cap 单调不增: %v -> %v", a.MeanLatencyS, b.MeanLatencyS)
		}
		if b.EnvelopeErrM < a.EnvelopeErrM {
			t.Fatalf("误差包络应随 cap 单调不减")
		}
	}
	w := SolveWindow(curve, p, float64(IncidentWaitMS)/1000.0, 3.0)
	t.Logf("window T_lo=%ds (lat=%.3fs hit=%.3f) T_hi=%ds rec=%ds recLat=%.3fs recHit=%.3f recErrP95=%.0f",
		w.TLoMS/1000, w.TLoLatencyS, w.TLoHitRate, w.THiMS/1000,
		w.RecommendedCapMS/1000, w.RecLatencyS, w.RecHitRate, w.RecP95ErrM)
	if !w.NonEmpty {
		t.Fatalf("窗口应为非空: T_lo=%d T_hi=%d", w.TLoMS, w.THiMS)
	}
	if w.TLoMS <= 0 || w.TLoMS >= w.THiMS {
		t.Fatalf("应有 0 < T_lo < T_hi: T_lo=%d T_hi=%d", w.TLoMS, w.THiMS)
	}
	if math.Abs(w.TLoLatencyS-w.TargetLatencyS) > 1e-9 {
		t.Fatalf("T_lo 处插值耗时应等于目标 %.3f，实为 %.3f", w.TargetLatencyS, w.TLoLatencyS)
	}
	if math.Abs(w.AchievedSpeedupLo-3.0) > 1e-9 {
		t.Fatalf("T_lo 处提速应恰为 3.0，实为 %.3f", w.AchievedSpeedupLo)
	}
	if w.RecommendedCapMS > w.THiMS {
		t.Fatal("推荐 cap 不得超过误差上界")
	}
	if env := ErrorEnvelopeM(float64(w.RecommendedCapMS)/1000, p.AccuracyFloorM, p.DriftRateMps); env > p.ErrBudgetM+1e-9 {
		t.Fatalf("推荐 cap 的误差包络 %.1f 超预算 %.0f", env, p.ErrBudgetM)
	}
	// 事故年龄 1920s 应落在反解窗口内：新策略能救回这条缓存。
	if int64(IncidentCacheAgeMS) < w.TLoMS || IncidentCacheAgeMS > w.RecommendedCapMS {
		t.Fatalf("事故年龄 %ds 应落在窗口/推荐点内 [%d,%d]",
			IncidentCacheAgeMS/1000, w.TLoMS/1000, w.RecommendedCapMS/1000)
	}
}

func TestWindowLowerBoundTracksSpeedTarget(t *testing.T) {
	p := DefaultPolicy()
	sessions := SimulateCohort(7, 4000, DefaultAgeMixture(), DefaultTimingModel())
	curve := Sweep(sessions, SweepCaps(), p)
	// 同一冷启动基准：要求的提速倍率越高（目标延迟越低），
	// 需要的命中率越高，反解出的年龄下界 T_lo 越大。
	lo2x := SolveWindow(curve, p, 8.0, 2.0) // 目标 4.0s
	lo4x := SolveWindow(curve, p, 8.0, 4.0) // 目标 2.0s
	if lo4x.TLoMS <= lo2x.TLoMS {
		t.Fatalf("提速目标越高，T_lo 应越大: 2x=%d 4x=%d", lo2x.TLoMS, lo4x.TLoMS)
	}
	if math.Abs(lo2x.TargetLatencyS-4.0) > 1e-9 || math.Abs(lo4x.TargetLatencyS-2.0) > 1e-9 {
		t.Fatalf("速度 SLO 目标延迟计算错误: %.3f / %.3f", lo2x.TargetLatencyS, lo4x.TargetLatencyS)
	}
}

func TestWindowUpperBoundTracksErrorBudget(t *testing.T) {
	base := DefaultPolicy()
	tight := base
	tight.ErrBudgetM = 300
	loose := base
	loose.ErrBudgetM = 900
	if tight.AgeUpperBoundMS() >= base.AgeUpperBoundMS() || base.AgeUpperBoundMS() >= loose.AgeUpperBoundMS() {
		t.Fatalf("误差预算越宽，T_hi 应越大: tight=%d base=%d loose=%d",
			tight.AgeUpperBoundMS(), base.AgeUpperBoundMS(), loose.AgeUpperBoundMS())
	}
}
