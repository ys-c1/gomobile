package loccold

import (
	"math"
	"math/rand"
	"sort"
)

// TimingModel 是端到端「进程启动 → 首屏出现带坐标的位置」的耗时模型（秒）。
//
// 秒级组件无法在无真机环境里直接测量，因此显式声明为标定参数：
// 冷定位总耗时中位数标定到事故实测 8.0s；缓存命中关键路径由
// 初始化 + 缓存读取裁决 + 首屏渲染组件求和得到 0.4s。
// 毫秒级的 Go 侧裁决/权限门控开销由 cmd/loccoldexp 做真实微基准测量。
type TimingModel struct {
	ProcInitS   float64 // 进程、桥接与定位模块初始化
	CacheReadS  float64 // 缓存读取 + 年龄裁决 + 桥接投递
	PaintS      float64 // 首屏渲染
	ColdMedianS float64 // 缓存未命中时冷定位首屏总耗时中位数（事故标定 8.0）
	ColdSigma   float64 // 冷定位耗时对数正态 sigma（离散度）
	HitMedianS  float64 // 缓存命中时首屏总耗时中位数（默认 0.4）
	HitSigma    float64 // 缓存命中耗时对数正态 sigma
}

// DefaultTimingModel 返回与事故叙述对齐的默认耗时模型。
func DefaultTimingModel() TimingModel {
	return TimingModel{
		ProcInitS:   0.20,
		CacheReadS:  0.05,
		PaintS:      0.15,
		ColdMedianS: float64(IncidentWaitMS) / 1000.0, // 8.0s
		ColdSigma:   0.18,
		HitMedianS:  0.40,
		HitSigma:    0.12,
	}
}

// AgeMixture 描述冷启动时缓存年龄的混合分布（秒）：
// 一部分是高频短间隔启动（缓存较新），一部分是隔了较久才回来的启动
// （覆盖事故里 32 分钟这条尾部）。两个分量均为对数正态。
type AgeMixture struct {
	ShortWeight  float64 // 短间隔分量权重
	ShortMedianS float64 // 短间隔分量年龄中位数
	ShortSigma   float64
	LongWeight   float64 // 长间隔分量权重（=1-ShortWeight）
	LongMedianS  float64 // 长间隔分量年龄中位数
	LongSigma    float64
}

// DefaultAgeMixture 标定队列年龄分布：70% 短间隔（中位 500s）、
// 30% 长间隔（中位 3600s）。其 70% 分位约在 17–18 分钟，
// 使速度侧反解下界 T_lo 落在约 18 分钟，与误差侧上界 T_hi≈37 分钟构成非空窗口。
func DefaultAgeMixture() AgeMixture {
	return AgeMixture{
		ShortWeight:  0.80,
		ShortMedianS: 500,
		ShortSigma:   0.75,
		LongWeight:   0.20,
		LongMedianS:  3600,
		LongSigma:    1.05,
	}
}

// Session 是一次模拟冷启动的回放样本：缓存年龄与两条路径的潜在耗时。
type Session struct {
	Index    int
	AgeS     float64 // 缓存年龄（秒）
	ColdLatS float64 // 若缓存不可用，冷定位首屏耗时（秒）
	HitLatS  float64 // 若缓存被接受，缓存首屏耗时（秒）
}

// SimulateCohort 用固定种子生成 N 个冷启动样本，保证结果可复放。
func SimulateCohort(seed int64, n int, age AgeMixture, tm TimingModel) []Session {
	r := rand.New(rand.NewSource(seed))
	out := make([]Session, n)
	for i := 0; i < n; i++ {
		ageS := sampleMixtureAge(r, age)
		cold := sampleLogNormal(r, tm.ColdMedianS, tm.ColdSigma)
		hit := sampleLogNormal(r, tm.HitMedianS, tm.HitSigma)
		out[i] = Session{Index: i, AgeS: ageS, ColdLatS: cold, HitLatS: hit}
	}
	return out
}

func sampleMixtureAge(r *rand.Rand, m AgeMixture) float64 {
	if r.Float64() < m.ShortWeight {
		return sampleLogNormal(r, m.ShortMedianS, m.ShortSigma)
	}
	return sampleLogNormal(r, m.LongMedianS, m.LongSigma)
}

// sampleLogNormal 生成中位数为 median、对数标准差为 sigma 的对数正态样本。
func sampleLogNormal(r *rand.Rand, median, sigma float64) float64 {
	return math.Exp(math.Log(median) + sigma*r.NormFloat64())
}

// CurvePoint 是扫描一个年龄上界 cap 时的队列统计。
type CurvePoint struct {
	CapMS        int64   `json:"cap_ms"`
	CapS         float64 `json:"cap_s"`
	HitRate      float64 `json:"hit_rate"`
	MeanLatencyS float64 `json:"mean_latency_s"`
	P50LatencyS  float64 `json:"p50_latency_s"`
	P90LatencyS  float64 `json:"p90_latency_s"`
	MeanErrM     float64 `json:"mean_err_m"`
	P95ErrM      float64 `json:"p95_err_m"`
	EnvelopeErrM float64 `json:"envelope_err_m"` // cap 处的误差包络 E(cap)
}

// SweepCaps 是默认扫描网格（毫秒），覆盖 1 分钟到 90 分钟并包含关键标记点。
func SweepCaps() []int64 {
	return []int64{
		60_000, 180_000, 300_000, 450_000, 600_000, 750_000, 900_000,
		1_050_000, 1_200_000, 1_500_000, 1_800_000, // 旧 TTL=30min
		IncidentCacheAgeMS, // 1920_000 事故缓存年龄
		2_100_000, 2_200_000, 2_400_000, 3_000_000,
		3_600_000, 4_500_000, 5_400_000,
	}
}

// Sweep 对每个 cap 回放整支队列：年龄 ≤ cap 的会话走缓存路径，其余走冷定位；
// 首屏误差按实际采用坐标计算（缓存用年龄包络，冷定位用精度底的新鲜点）。
func Sweep(sessions []Session, caps []int64, p Policy) []CurvePoint {
	out := make([]CurvePoint, 0, len(caps))
	for _, capMS := range caps {
		capS := float64(capMS) / 1000
		lats := make([]float64, 0, len(sessions))
		errs := make([]float64, 0, len(sessions))
		hits := 0
		for _, s := range sessions {
			if s.AgeS <= capS {
				hits++
				lats = append(lats, s.HitLatS)
				errs = append(errs, ErrorEnvelopeM(s.AgeS, p.AccuracyFloorM, p.DriftRateMps))
			} else {
				lats = append(lats, s.ColdLatS)
				// 冷定位拿到的是新鲜高精度点，误差约为精度底。
				errs = append(errs, p.AccuracyFloorM)
			}
		}
		sort.Float64s(lats)
		sort.Float64s(errs)
		n := len(sessions)
		cp := CurvePoint{
			CapMS:        capMS,
			CapS:         capS,
			HitRate:      float64(hits) / float64(n),
			MeanLatencyS: mean(lats),
			P50LatencyS:  percentileSorted(lats, 0.50),
			P90LatencyS:  percentileSorted(lats, 0.90),
			MeanErrM:     mean(errs),
			P95ErrM:      percentileSorted(errs, 0.95),
			EnvelopeErrM: ErrorEnvelopeM(capS, p.AccuracyFloorM, p.DriftRateMps),
		}
		out = append(out, cp)
	}
	return out
}

func mean(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	var sum float64
	for _, x := range xs {
		sum += x
	}
	return sum / float64(len(xs))
}

// percentileSorted 对已升序切片取近邻百分位（线性插值）。
func percentileSorted(sorted []float64, q float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n == 1 {
		return sorted[0]
	}
	pos := q * float64(n-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	frac := pos - float64(lo)
	return sorted[lo]*(1-frac) + sorted[hi]*frac
}

// InterpolateCurve 在扫描曲线上按 cap 线性插值，返回该 cap 处的统计。
// 调用方保证 cap 落在曲线端点范围内。
func InterpolateCurve(curve []CurvePoint, capMS int64) CurvePoint {
	if len(curve) == 0 {
		return CurvePoint{}
	}
	if capMS <= curve[0].CapMS {
		return curve[0]
	}
	last := curve[len(curve)-1]
	if capMS >= last.CapMS {
		return last
	}
	for i := 1; i < len(curve); i++ {
		a, b := curve[i-1], curve[i]
		if capMS <= b.CapMS {
			frac := float64(capMS-a.CapMS) / float64(b.CapMS-a.CapMS)
			return CurvePoint{
				CapMS:        capMS,
				CapS:         float64(capMS) / 1000,
				HitRate:      a.HitRate + frac*(b.HitRate-a.HitRate),
				MeanLatencyS: a.MeanLatencyS + frac*(b.MeanLatencyS-a.MeanLatencyS),
				P50LatencyS:  a.P50LatencyS + frac*(b.P50LatencyS-a.P50LatencyS),
				P90LatencyS:  a.P90LatencyS + frac*(b.P90LatencyS-a.P90LatencyS),
				MeanErrM:     a.MeanErrM + frac*(b.MeanErrM-a.MeanErrM),
				P95ErrM:      a.P95ErrM + frac*(b.P95ErrM-a.P95ErrM),
				EnvelopeErrM: ErrorEnvelopeM(float64(capMS)/1000, 50, 0.25),
			}
		}
	}
	return last
}

// Window 是反解出的可用年龄上界区间 [TLo, THi] 及工作点。
type Window struct {
	TLoMS             int64   `json:"t_lo_ms"`                // 速度侧下界：满足提速 SLO 的最小 cap
	THiMS             int64   `json:"t_hi_ms"`                // 误差侧上界：误差预算反解的最大 cap
	TargetLatencyS    float64 `json:"target_latency_s"`       // 速度 SLO：ColdStartS/TargetSpeedup
	TargetSpeedup     float64 `json:"target_speedup"`         // 目标提速倍率（3）
	ColdStartS        float64 `json:"cold_start_s"`           // 冷启动基准耗时（事故实测 8.0）
	TLoLatencyS       float64 `json:"t_lo_latency_s"`         // TLo 处队列平均首屏耗时（≈目标）
	TLoHitRate        float64 `json:"t_lo_hit_rate"`          // TLo 处命中率
	AchievedSpeedupLo float64 `json:"achieved_speedup_at_lo"` // ColdStartS/TLoLatencyS
	RecommendedCapMS  int64   `json:"recommended_cap_ms"`     // 区间内、按 5 分钟取整且不超 THi 的推荐 cap
	RecLatencyS       float64 `json:"rec_latency_s"`
	RecHitRate        float64 `json:"rec_hit_rate"`
	RecP95ErrM        float64 `json:"rec_p95_err_m"`
	RecEnvelopeErrM   float64 `json:"rec_envelope_err_m"`
	NonEmpty          bool    `json:"non_empty"`
}

// SolveWindow 从扫描曲线与策略参数反解可用年龄区间。
//
//   - 上界 THi 是解析解：误差包络等于 ErrBudget；
//   - 下界 TLo 是速度 SLO 反解：队列平均首屏耗时 ≤ ColdStartS/TargetSpeedup
//     的最小 cap，在曲线上线性插值求交。冷启动越慢或目标提速越高，TLo 越大。
func SolveWindow(curve []CurvePoint, p Policy, coldStartS, targetSpeedup float64) Window {
	target := coldStartS / targetSpeedup
	w := Window{
		THiMS:          p.AgeUpperBoundMS(),
		TargetLatencyS: target,
		TargetSpeedup:  targetSpeedup,
		ColdStartS:     coldStartS,
	}
	// 在递减的平均耗时曲线上找与 target 的交点。
	for i := 1; i < len(curve); i++ {
		a, b := curve[i-1], curve[i]
		if a.MeanLatencyS >= target && b.MeanLatencyS <= target && a.MeanLatencyS > b.MeanLatencyS {
			frac := (a.MeanLatencyS - target) / (a.MeanLatencyS - b.MeanLatencyS)
			capMS := float64(a.CapMS) + frac*float64(b.CapMS-a.CapMS)
			w.TLoMS = int64(capMS + 0.5)
			w.TLoLatencyS = target
			w.TLoHitRate = a.HitRate + frac*(b.HitRate-a.HitRate)
			w.AchievedSpeedupLo = coldStartS / target
			break
		}
	}
	if w.TLoMS == 0 {
		// 曲线始终压不到目标：以下界取扫描最大 cap 并如实记录。
		last := curve[len(curve)-1]
		w.TLoMS = last.CapMS
		w.TLoLatencyS = last.MeanLatencyS
		w.TLoHitRate = last.HitRate
		w.AchievedSpeedupLo = coldStartS / last.MeanLatencyS
	}
	// 推荐 cap：不超过 THi 的最大 300s 整数倍（策略友好的 5 分钟网格）。
	grid := int64(300_000)
	rec := (w.THiMS / grid) * grid
	if rec < w.TLoMS {
		rec = w.TLoMS
	}
	w.RecommendedCapMS = rec
	recPoint := InterpolateCurve(curve, rec)
	w.RecLatencyS = recPoint.MeanLatencyS
	w.RecHitRate = recPoint.HitRate
	w.RecP95ErrM = recPoint.P95ErrM
	w.RecEnvelopeErrM = ErrorEnvelopeM(float64(rec)/1000, p.AccuracyFloorM, p.DriftRateMps)
	w.NonEmpty = w.TLoMS <= w.THiMS
	return w
}
