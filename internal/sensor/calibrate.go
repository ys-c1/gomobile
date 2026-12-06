package sensor

import "time"

// SweepGrid 是扫描用的频率网格（Hz），覆盖从最低档到最高档，
// 在膝点附近加密（16/20/25/32）。
var SweepGrid = []float64{1, 2, 5, 8, 10, 12, 16, 20, 25, 32, 40, 50, 64, 80, 100}

// DefaultCompletenessTarget 是“数据完整可用”的门槛：95% 地面真值特征被命中。
const DefaultCompletenessTarget = 0.95

// SweepRow 是一个频率扫描点的完整核对结果。
type SweepRow struct {
	Hz              float64 `json:"hz"`
	Samples         int     `json:"samples"`      // 一小时内的理论采样数
	Captured        float64 `json:"captured"`     // 相位期望等效命中特征数
	Guaranteed      int     `json:"guaranteed"`   // 任意采样相位都必中的特征数
	Total           int     `json:"total"`        // 特征总数
	Completeness    float64 `json:"completeness"` // 相位期望完整率 0..1
	PowerMW         float64 `json:"powerMW"`
	EnergyMJPerHour float64 `json:"energyMJPerHour"`
	DrainPctPerHour float64 `json:"drainPctPerHour"`
}

// Sweep 在频率网格上逐点核对数据完整性与耗电。
func Sweep(prof Profile, tr Trace, grid []float64, capMJ float64) []SweepRow {
	if capMJ <= 0 {
		capMJ = DefaultBatteryCapMJ
	}
	rows := make([]SweepRow, 0, len(grid))
	for _, hz := range grid {
		equivalent, guaranteed, total, recall := tr.PhaseCompleteness(hz)
		energy := prof.EnergyMJ(hz, time.Hour)
		rows = append(rows, SweepRow{
			Hz:              hz,
			Samples:         int(float64(tr.DurationMS)/1000*hz + 0.5),
			Captured:        equivalent,
			Guaranteed:      guaranteed,
			Total:           total,
			Completeness:    recall,
			PowerMW:         prof.PowerMW(hz),
			EnergyMJPerHour: energy,
			DrainPctPerHour: energy / capMJ * 100,
		})
	}
	return rows
}

// EndpointDelta 核对区间两端的完整性与耗电差值。
type EndpointDelta struct {
	Low               SweepRow `json:"low"`
	High              SweepRow `json:"high"`
	CompletenessDelta float64  `json:"completenessDelta"` // high-low（百分点口径用比值亦可）
	EnergyDeltaMJ     float64  `json:"energyDeltaMJ"`
	DrainDeltaPct     float64  `json:"drainDeltaPct"`
	EnergyRatio       float64  `json:"energyRatio"` // high/low
}

// CompareEndpoints 计算两端差值。
func CompareEndpoints(low, high SweepRow) EndpointDelta {
	delta := EndpointDelta{
		Low:               low,
		High:              high,
		CompletenessDelta: high.Completeness - low.Completeness,
		EnergyDeltaMJ:     high.EnergyMJPerHour - low.EnergyMJPerHour,
		DrainDeltaPct:     high.DrainPctPerHour - low.DrainPctPerHour,
	}
	if low.EnergyMJPerHour > 0 {
		delta.EnergyRatio = high.EnergyMJPerHour / low.EnergyMJPerHour
	}
	return delta
}

// Interval 划出的采样频率可用区间及两端核对结果。
type Interval struct {
	Target          float64       `json:"target"` // 完整率门槛
	LowHz           float64       `json:"lowHz"`  // 首个达标的网格率（区间下端，策略保底目标）
	LowRow          SweepRow      `json:"lowRow"`
	HighHz          float64       `json:"highHz"` // 首个 100% 命中的网格率（完整率饱和点，区间上端）
	HighRow         SweepRow      `json:"highRow"`
	CrossHzInterpol float64       `json:"crossHzInterpol"` // 相邻扫描点线性插值得到的 95% 交点
	Band            EndpointDelta `json:"band"`            // [Low, High] 两端核对
	OuterMinHz      float64       `json:"outerMinHz"`      // 画像最低频（临界兜底）
	OuterMinRow     SweepRow      `json:"outerMinRow"`
	OuterMaxHz      float64       `json:"outerMaxHz"` // 画像最高频（现状写死档）
	OuterMaxRow     SweepRow      `json:"outerMaxRow"`
	Outer           EndpointDelta `json:"outer"` // [Min, Max] 全范围两端核对
}

// AnalyzeInterval 从扫描行划出可用区间：
// 下端 = 第一个完整率 ≥ target 的网格点；上端 = 第一个完整率 == 1 的网格点
// （超过它数据不再变好，只增加耗电）。同时给出画像全范围两端的核对。
func AnalyzeInterval(rows []SweepRow, prof Profile, target float64) Interval {
	if target <= 0 || target > 1 {
		target = DefaultCompletenessTarget
	}
	out := Interval{Target: target}

	lowIdx, highIdx := -1, -1
	for i := range rows {
		if lowIdx < 0 && rows[i].Completeness >= target-1e-12 {
			lowIdx = i
		}
		if highIdx < 0 && rows[i].Completeness >= 1-1e-12 {
			highIdx = i
		}
	}
	if lowIdx < 0 {
		lowIdx = len(rows) - 1 // 扫描范围内无达标点，退化为最高点并由调用方/报告标注
	}
	if highIdx < 0 {
		highIdx = len(rows) - 1
	}
	if highIdx < lowIdx {
		highIdx = lowIdx
	}
	out.LowRow = rows[lowIdx]
	out.LowHz = rows[lowIdx].Hz
	out.HighRow = rows[highIdx]
	out.HighHz = rows[highIdx].Hz
	out.Band = CompareEndpoints(out.LowRow, out.HighRow)

	// 线性插值求门槛交点（落在 lowIdx 与其前一个点之间）。
	out.CrossHzInterpol = out.LowHz
	if lowIdx > 0 {
		prev, cur := rows[lowIdx-1], rows[lowIdx]
		if cur.Completeness > prev.Completeness {
			t := (target - prev.Completeness) / (cur.Completeness - prev.Completeness)
			if t < 0 {
				t = 0
			}
			if t > 1 {
				t = 1
			}
			out.CrossHzInterpol = prev.Hz + t*(cur.Hz-prev.Hz)
		}
	}

	// 画像全范围两端：取网格中最接近 Min/Max 的行（基准网格恰好含 1 与 100）。
	minRow, maxRow := rows[0], rows[len(rows)-1]
	for _, r := range rows {
		if r.Hz <= prof.MinHz+1e-9 {
			minRow = r
		}
		if r.Hz >= prof.MaxHz-1e-9 {
			maxRow = r
		}
	}
	out.OuterMinRow = minRow
	out.OuterMinHz = minRow.Hz
	out.OuterMaxRow = maxRow
	out.OuterMaxHz = maxRow.Hz
	out.Outer = CompareEndpoints(out.OuterMinRow, out.OuterMaxRow)
	return out
}
