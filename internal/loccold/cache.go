// Package loccold 处理冷启动首屏定位的缓存年龄策略。
//
// 事故背景：冷启动第一次定位等待约 8 秒。排查确认端上存在上次定位缓存，
// 但缓存年龄超过现行半小时硬阈值被直接丢弃，首屏只能同步等待冷 GNSS 定位。
//
// 本包把「可接受缓存年龄上界 T」与两个量做成可复算的模型：
//   - 首屏耗时 L(T)：T 越大，缓存命中率越高，队列平均首屏越快（单调不增）；
//   - 位置误差 E(T)：T 越大，缓存点越旧，相对真实位置的偏差越大（单调不减）。
//
// 据此可反解年龄上界的可用区间 [T_lo, T_hi]：
//   - T_hi 由允许的位置偏差（误差预算）反解；
//   - T_lo 由冷启动定位耗时与目标提速倍率反解（速度 SLO）。
package loccold

import (
	"fmt"
	"sync"

	"gomobile/internal/model"
)

// 裁决原因，同时作为数据里的稳定枚举。
const (
	ReasonNoCache     = "no-cache"        // 没有缓存，只能走冷定位
	ReasonCacheHit    = "cache-hit"       // 缓存通过裁决，可直接用于首屏
	ReasonAgeTooOld   = "age-exceeds-max" // 超过固定年龄上界（旧策略）
	ReasonErrorBudget = "error-budget"    // 误差包络超过预算（调优策略）
)

// 事故与现行策略的标定常量（与事故叙述一一对应）。
const (
	// LegacyMaxAgeMS 旧版本的缓存硬 TTL：半小时，超龄直接丢弃。
	LegacyMaxAgeMS int64 = 30 * 60 * 1000
	// IncidentCacheAgeMS 事故中那条缓存的年龄：32 分钟，刚好越过半小时线。
	IncidentCacheAgeMS int64 = 32 * 60 * 1000
	// IncidentWaitMS 事故实测的冷启动首次定位等待（毫秒）。
	IncidentWaitMS int64 = 8000
)

// Cache 是最近一次定位缓存，对应端上持久化的 last-known fix。
// 时钟由调用方注入（nowMS/savedAtMS 同源），保证实验可确定性复放。
type Cache struct {
	mu        sync.Mutex
	fix       model.Fix
	savedAtMS int64
	ok        bool
}

// Put 写入或覆盖缓存。
func (c *Cache) Put(f model.Fix, savedAtMS int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fix, c.savedAtMS, c.ok = f, savedAtMS, true
}

// Lookup 返回缓存点与其年龄（毫秒）。纯读取，不做策略裁决。
func (c *Cache) Lookup(nowMS int64) (model.Fix, int64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.ok {
		return model.Fix{}, 0, false
	}
	return c.fix, nowMS - c.savedAtMS, true
}

// Decision 是一次冷启动缓存裁决。
type Decision struct {
	Accept     bool    `json:"accept"`        // 是否用缓存渲染首屏
	Reason     string  `json:"reason"`        // 见 Reason* 常量
	AgeMS      int64   `json:"age_ms"`        // 缓存年龄
	EstErrP95M float64 `json:"est_err_p95_m"` // 该年龄下偏差的 p95 包络（米）
}

func (d Decision) String() string {
	verdict := "丢弃"
	if d.Accept {
		verdict = "命中"
	}
	return fmt.Sprintf("%s age=%ds estErrP95=%.0fm reason=%s",
		verdict, d.AgeMS/1000, d.EstErrP95M, d.Reason)
}

// Policy 是缓存准入策略的全部可调参数（与 api.Options 同为参数声明处）。
type Policy struct {
	// MaxAgeMS 固定年龄上界；旧策略取 LegacyMaxAgeMS（30 分钟）。
	MaxAgeMS int64
	// AccuracyFloorM 缓存点自身精度的 p95 下限，对齐 DefaultOptions.MinAccuracyM=50。
	AccuracyFloorM float64
	// DriftRateMps 缓存年龄每增加一秒，真实位置相对缓存点的 p95 位移增量（米/秒）。
	DriftRateMps float64
	// ErrBudgetM 业务允许的首屏位置偏差上界（米）。
	ErrBudgetM float64
}

// DefaultPolicy 返回本次分析标定的策略参数。
//
// 漂移速率 0.25 m/s（约 0.9 km/h）是「设备与上次定位位置之间」的有效
// p95 位移率：混合了静止停留与步行/通勤小段移动；32 分钟对应约 480m 漂移，
// 叠加 50m 精度底，p95 偏差约 530m，落在 600m 预算内（即「最多几百米」）。
func DefaultPolicy() Policy {
	return Policy{
		MaxAgeMS:       LegacyMaxAgeMS,
		AccuracyFloorM: 50,
		DriftRateMps:   0.25,
		ErrBudgetM:     600,
	}
}

// ErrorEnvelopeM 计算年龄 ageS 秒时缓存位置相对真实位置的 p95 偏差包络：
//
//	E(a) = AccuracyFloor + DriftRate * a
//
// 小范围平面近似下位移与时间近似线性；这是保守的上界模型，用于裁决而非统计拟合。
func ErrorEnvelopeM(ageS, accuracyFloorM, driftRateMps float64) float64 {
	if ageS < 0 {
		ageS = 0
	}
	return accuracyFloorM + driftRateMps*ageS
}

// AgeUpperBoundMS 由误差预算反解年龄上界 T_hi：
//
//	ErrBudget = AccuracyFloor + DriftRate*T_hi  =>  T_hi = (ErrBudget-AccuracyFloor)/DriftRate
func (p Policy) AgeUpperBoundMS() int64 {
	t := (p.ErrBudgetM - p.AccuracyFloorM) / p.DriftRateMps
	if t <= 0 {
		return 0
	}
	return int64(t*1000 + 0.5)
}

// Admit 用固定年龄上界裁决（事故旧策略）：年龄 ≤ MaxAgeMS 才接受。
func (p Policy) Admit(ageMS int64) Decision {
	if ageMS < 0 {
		ageMS = 0
	}
	err := ErrorEnvelopeM(float64(ageMS)/1000, p.AccuracyFloorM, p.DriftRateMps)
	if ageMS <= p.MaxAgeMS {
		return Decision{Accept: true, Reason: ReasonCacheHit, AgeMS: ageMS, EstErrP95M: err}
	}
	return Decision{Accept: false, Reason: ReasonAgeTooOld, AgeMS: ageMS, EstErrP95M: err}
}

// AdmitByBudget 用误差预算裁决（调优策略）：p95 偏差包络不超过预算即接受，
// 等价于把年龄上界放宽到 AgeUpperBoundMS，但判据直接绑定位置偏差而非固定时间。
func (p Policy) AdmitByBudget(ageMS int64) Decision {
	if ageMS < 0 {
		ageMS = 0
	}
	err := ErrorEnvelopeM(float64(ageMS)/1000, p.AccuracyFloorM, p.DriftRateMps)
	if err <= p.ErrBudgetM {
		return Decision{Accept: true, Reason: ReasonCacheHit, AgeMS: ageMS, EstErrP95M: err}
	}
	return Decision{Accept: false, Reason: ReasonErrorBudget, AgeMS: ageMS, EstErrP95M: err}
}
