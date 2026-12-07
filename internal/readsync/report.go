package readsync

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// Check 是一条可机器核对的结论（实验/测试共用）。
type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// Calibration 记录“同步 / 不同步”两版摊开所用同一批轨迹的标定。
type Calibration struct {
	// GivenRepeatRate 是题设观测到的重复阅读占比 0.31。
	GivenRepeatRate float64 `json:"givenRepeatRate"`
	// RepeatNotifications 是在两台设备上各读一次的通知数（第二次即重复阅读）。
	RepeatNotifications int `json:"repeatNotifications"`
	SingleNotifications int `json:"singleNotifications"`
	UnreadNotifications int `json:"unreadNotifications"`
	TotalNotifications  int `json:"totalNotifications"`
	TotalClicks         int `json:"totalClicks"`
	// ExpectedRepeatReads = RepeatNotifications；ExpectedRepeatRate = 310/1000。
	ExpectedRepeatReads int     `json:"expectedRepeatReads"`
	ExpectedRepeatRate  float64 `json:"expectedRepeatRate"`
}

// RunMetrics 是一个版本（no-sync / sync）在同一批轨迹上的运行指标。
type RunMetrics struct {
	Variant            string  `json:"variant"`
	Notifications      int     `json:"notifications"`
	RawClicks          int     `json:"rawClicks"`
	StateChangedClicks int     `json:"stateChangedClicks"`
	FirstReads         int     `json:"firstReads"`
	RepeatReads        int     `json:"repeatReads"`
	RepeatReadRate     float64 `json:"repeatReadRate"`
	DuplicateClicks    int     `json:"duplicateClicks"`
	ServerReceipts     int     `json:"serverReceipts"`
	PostCalls          int     `json:"postCalls"`
	PullCalls          int     `json:"pullCalls"`
	SyncCycles         int     `json:"syncCycles"`
	SyncErrors         int     `json:"syncErrors"`
	StaleRejected      int     `json:"staleRejected"`
	IdempotentReplays  int     `json:"idempotentReplays"`
	InRunTransportMS   float64 `json:"inRunTransportMs"`
	PullLatencyP50MS   float64 `json:"pullLatencyP50Ms"`
	PullLatencyP95MS   float64 `json:"pullLatencyP95Ms"`
	PullLatencyMaxMS   float64 `json:"pullLatencyMaxMs"`
}

// LatencyProbe 是对真实注入延迟的服务端做的拉取/上报耗时采样。
type LatencyProbe struct {
	PullSamples   int       `json:"pullSamples"`
	PostSamples   int       `json:"postSamples"`
	PullMeanMS    float64   `json:"pullMeanMs"`
	PullP50MS     float64   `json:"pullP50Ms"`
	PullP95MS     float64   `json:"pullP95Ms"`
	PullMaxMS     float64   `json:"pullMaxMs"`
	PostMeanMS    float64   `json:"postMeanMs"`
	PostP95MS     float64   `json:"postP95Ms"`
	PullSamplesMS []float64 `json:"pullSamplesMs"`
}

// DupClickBench 是本机重复点击幂等路径的微基准。
type DupClickBench struct {
	Iterations   int     `json:"iterations"`
	DupClickNsOp float64 `json:"dupClickNsPerOp"`
	NewReadNsOp  float64 `json:"newReadNsPerOp"`
}

// CostModel 是差值对账用到的成本假设（实测部分见各指标）。
type CostModel struct {
	PerRepeatHandlingMS float64 `json:"perRepeatHandlingMs"`
	Note                string  `json:"note"`
}

// Reconciliation 核对“同步后重复点击”与“拉取耗时”之间的差值。
type Reconciliation struct {
	RepeatReadsNoSync   int     `json:"repeatReadsNoSync"`
	RepeatReadsSync     int     `json:"repeatReadsSync"`
	DeltaRepeatReads    int     `json:"deltaRepeatReads"`
	DuplicateClicksSync int     `json:"duplicateClicksSync"`
	PullCallsSync       int     `json:"pullCallsSync"`
	PostCallsSync       int     `json:"postCallsSync"`
	WastedRepeatMS      float64 `json:"wastedRepeatMs"`
	ModeledTransportMS  float64 `json:"modeledTransportMs"`
	DupClickCostMS      float64 `json:"dupClickCostMs"`
	NetSavingMS         float64 `json:"netSavingMs"`
	PullP95MS           float64 `json:"pullP95Ms"`
	DupClickNsPerOp     float64 `json:"dupClickNsPerOp"`
	LatencyGapRatio     float64 `json:"latencyGapRatio"` // 一次拉取 p50 耗时 / 一次重复点击本机处理耗时
	LatencyGapMS        float64 `json:"latencyGapMs"`    // PullP50MS - 重复点击单次毫秒
	CheckDeltaClicks    bool    `json:"checkDeltaClicks"`
	CheckSyncZeroRepeat bool    `json:"checkSyncZeroRepeat"`
	CheckLatencyGap     bool    `json:"checkLatencyGap"`
}

// ScenarioReport 是离线补传 / LWW / 重试超时 / 幂等等保障场景的结果。
type ScenarioReport struct {
	Name   string  `json:"name"`
	OK     bool    `json:"ok"`
	Detail string  `json:"detail"`
	Checks []Check `json:"checks"`
}

// Report 是一次完整实验的可落盘结果。
type Report struct {
	Title         string           `json:"title"`
	GeneratedAtMS int64            `json:"generatedAtMs"`
	Calibration   Calibration      `json:"calibration"`
	NoSync        RunMetrics       `json:"noSync"`
	Sync          RunMetrics       `json:"sync"`
	Latency       LatencyProbe     `json:"latencyProbe"`
	DupClick      DupClickBench    `json:"dupClickBench"`
	CostModel     CostModel        `json:"costModel"`
	Recon         Reconciliation   `json:"reconciliation"`
	Scenarios     []ScenarioReport `json:"scenarios"`
	Checks        []Check          `json:"checks"`
	AllPass       bool             `json:"allPass"`
}

// WriteReport 把报告以缩进 JSON 写入 path（自动建目录）。
func WriteReport(path string, r *Report) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}

// percentile 用最近秩法求百分位（p∈[0,100]），输入会被排序。
func percentile(xs []float64, p float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	sort.Float64s(xs)
	idx := int(p/100*float64(len(xs)+1)) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(xs) {
		idx = len(xs) - 1
	}
	return xs[idx]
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

func durationsToMS(ds []time.Duration) []float64 {
	out := make([]float64, len(ds))
	for i, d := range ds {
		out[i] = float64(d) / float64(time.Millisecond)
	}
	return out
}
