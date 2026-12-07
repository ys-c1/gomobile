package chunk

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"time"
)

// HeadroomMS 是推荐档在帧预算之外额外留出的余量（给页面常规工作与相位抖动）。
// 与 BaseFrameWorkMS 合计预留 6ms：单片页面阻塞安全线 ≈ 10.7ms。
const HeadroomMS = 3.0

// BridgeHopRTTMS 是单次桥接往返的经验耗时假设（JS↔原生 call），
// 用于把“往返次数”折算成串行过桥估时；真机可用实测替换。
const BridgeHopRTTMS = 2.0

// MaxHappyBridgeCalls 是推荐区间下沿的桥调用数预算（零丢包、全新协商）：
// 超过它说明片太碎、每片固定过桥开销主导（按 2ms/次约 >2s 串行过桥）。
const MaxHappyBridgeCalls = 1024

// SweepGrid 是分片大小扫描网格（单片原始字节）。3000 附近对应老原生固定档反推值。
var SweepGrid = []int{
	1 << 10, 2 << 10, 2900, 4 << 10, 6 << 10, 8 << 10,
	12 << 10, 16 << 10, 24 << 10, 32 << 10, 48 << 10, 64 << 10, 128 << 10, 256 << 10,
}

// Point 是一个分片尺寸档的两端成本与往返核对结果。
type Point struct {
	ChunkBytes int    `json:"chunk_bytes"`
	Label      string `json:"label"` // baseline / legacy / grid

	Batches       int     `json:"batches"`
	MinBatchBytes int     `json:"min_batch_bytes"`
	MaxBatchBytes int     `json:"max_batch_bytes"`
	AvgBatchBytes float64 `json:"avg_batch_bytes"`
	MinRecords    int     `json:"min_records_per_batch"`
	MaxRecords    int     `json:"max_records_per_batch"`

	// Go 原生端实测（本仓库 runtime，真实计时）。
	GoEncodeMaxMS   float64 `json:"go_encode_max_ms"`   // 最大批 marshal 平均耗时
	GoDecodeMaxMS   float64 `json:"go_decode_max_ms"`   // 最大批 unmarshal 平均耗时
	GoEncodeTotalMS float64 `json:"go_encode_total_ms"` // 全部分批 marshal 一轮总耗时（中位数）
	GoDecodeTotalMS float64 `json:"go_decode_total_ms"` // 全部分批 unmarshal 一轮总耗时（中位数）

	// 页面侧桥接序列化模型：题面锚定不分片全量阻塞 FieldBlockMS，
	// 桥接编码成本按字节线性分摊到各批。
	PageSliceMaxMS float64 `json:"page_slice_max_ms"`
	PageSliceAvgMS float64 `json:"page_slice_avg_ms"`

	// 帧预算判定。
	FitsFrame     bool `json:"fits_60hz_frame"`         // 最大单片模型耗时 < 一帧预算
	WithHeadroom  bool `json:"with_recommend_headroom"` // 再加 Base+Headroom 仍在帧内
	OverBudgetCnt int  `json:"over_budget_slices"`      // 模型耗时 ≥ 帧预算的片数

	// 线长与往返（零丢包 happy path）。
	WireTotalBytes int     `json:"wire_total_bytes"`
	NegotiationRTT int     `json:"negotiation_rtt"`
	StatusRTT      int     `json:"status_rtt"`
	BridgeCalls    int     `json:"bridge_calls"`                  // = Batches + NegotiationRTT + StatusRTT（请求-回包桥模型）
	ControlRTT     int     `json:"control_rtt"`                   // = NegotiationRTT + StatusRTT
	HopWallMS      float64 `json:"modeled_serial_bridge_wall_ms"` // BridgeCalls * BridgeHopRTTMS

	// 卡顿帧模型（帧节拍调度，见 JankFramesPaced）。
	JankFrames int     `json:"jank_frames"`
	JankShare  float64 `json:"jank_share"`
}

// Band 是数据驱动的推荐分片区间。
type Band struct {
	LoBytes        int    `json:"lo_bytes"`
	HiBytes        int    `json:"hi_bytes"`
	DefaultBytes   int    `json:"default_bytes"`
	LoRecords      int    `json:"lo_records_per_batch"`
	HiRecords      int    `json:"hi_records_per_batch"`
	DefaultRecords int    `json:"default_records_per_batch"`
	LoBridgeCalls  int    `json:"lo_bridge_calls"`
	HiBridgeCalls  int    `json:"hi_bridge_calls"`
	Reason         string `json:"reason"`
}

// SweepResult 是完整扫描 + 基线 + 推荐区间。
type SweepResult struct {
	CorpusBytes int     `json:"corpus_bytes"`
	CorpusCount int     `json:"corpus_count"`
	TraceFrames int     `json:"trace_frames"`
	Baseline    *Point  `json:"baseline"`
	Points      []Point `json:"points"`
	Band        *Band   `json:"band"`
	LegacyChunk int     `json:"legacy_chunk_bytes"`
}

// timeAvg 跑 reps 次 fn 返回平均毫秒。
func timeAvg(reps int, fn func()) float64 {
	if reps < 1 {
		reps = 1
	}
	// 预热一次，避免首次分配/缓存影响。
	fn()
	t0 := time.Now()
	for i := 0; i < reps; i++ {
		fn()
	}
	return float64(time.Since(t0)) / float64(reps) / 1e6
}

// medianRound 跑 rounds 轮整组操作，返回中位数毫秒。
func medianRound(rounds int, fn func()) float64 {
	durs := make([]float64, 0, rounds)
	for r := 0; r < rounds; r++ {
		t0 := time.Now()
		fn()
		durs = append(durs, float64(time.Since(t0))/1e6)
	}
	sort.Float64s(durs)
	return durs[len(durs)/2]
}

// JankFramesPaced 用帧节拍模型统计错过的帧截止点：
// 每个分片是一个不可拆分的主线程同步任务，推荐发送纪律下逐片让出，
// 片长 d 从帧边界开始时，错过的截止点数为 floor(d / FrameBudgetMS)。
// 不分片单任务 d=3000 → 180 帧，配合 TraceFrames 得到 31%。
func JankFramesPaced(sliceMS []float64) int {
	jank := 0
	for _, d := range sliceMS {
		jank += int(math.Floor(d / FrameBudgetMS))
	}
	return jank
}

// evaluatePoint 对一个分片档做实测与模型核算。
func evaluatePoint(corpus []Record, corpusBytes int, target int, label string) Point {
	batches, err := BatchEncode(corpus, target)
	if err != nil {
		panic(err)
	}
	n := len(batches)

	// 解码全部批，得到类型化分组（同时作为解码计时与编码计时的输入）。
	groups := make([][]Record, n)
	maxIdx := 0
	maxB, minB := 0, math.MaxInt
	recCounts := make([]int, n)
	for i, b := range batches {
		var g []Record
		if err := json.Unmarshal(b, &g); err != nil {
			panic(err)
		}
		groups[i] = g
		recCounts[i] = len(g)
		if len(b) > maxB {
			maxB, maxIdx = len(b), i
		}
		if len(b) < minB {
			minB = len(b)
		}
	}

	// 最大批的单片编/解码稳定计时（重复次数按批大小自适应，保证总计时合理）。
	reps := 300000 / max(1, maxB)
	if reps < 3 {
		reps = 3
	}
	if reps > 200 {
		reps = 200
	}
	maxGroup := groups[maxIdx]
	goEncMax := timeAvg(reps, func() { _, _ = json.Marshal(maxGroup) })
	goDecMax := timeAvg(reps, func() { var x []Record; _ = json.Unmarshal(batches[maxIdx], &x) })

	// 整轮全部批的编/解码总耗时（3 轮取中位）。
	goEncTotal := medianRound(3, func() {
		for _, g := range groups {
			_, _ = json.Marshal(g)
		}
	})
	goDecTotal := medianRound(3, func() {
		for _, b := range batches {
			var x []Record
			_ = json.Unmarshal(b, &x)
		}
	})

	// 页面桥接成本按字节线性锚定到 FieldBlockMS。
	sliceMS := make([]float64, n)
	maxPage, sumPage := 0.0, 0.0
	over := 0
	wireTotal := 0
	tid := "t-report-0000000000000001" // 固定 22 字符，接近真实 TID 宽度
	maxRec, minRec := recCounts[0], recCounts[0]
	for i, b := range batches {
		d := FieldBlockMS * float64(len(b)) / float64(corpusBytes)
		sliceMS[i] = d
		sumPage += d
		if d > maxPage {
			maxPage = d
		}
		if d >= FrameBudgetMS {
			over++
		}
		if recCounts[i] > maxRec {
			maxRec = recCounts[i]
		}
		if recCounts[i] < minRec {
			minRec = recCounts[i]
		}
		wireTotal += NewDataFrame(tid, i, n, b).WireSize()
	}

	trace := TraceFrames()
	jank := JankFramesPaced(sliceMS)
	p := Point{
		ChunkBytes: target, Label: label, Batches: n,
		MinBatchBytes: minB, MaxBatchBytes: maxB,
		AvgBatchBytes: float64(corpusBytes) / float64(n),
		MinRecords:    minRec, MaxRecords: maxRec,
		GoEncodeMaxMS: round4(goEncMax), GoDecodeMaxMS: round4(goDecMax),
		GoEncodeTotalMS: round3(goEncTotal), GoDecodeTotalMS: round3(goDecTotal),
		PageSliceMaxMS: round3(maxPage), PageSliceAvgMS: round3(sumPage / float64(n)),
		FitsFrame:      maxPage+BaseFrameWorkMS <= FrameBudgetMS,
		WithHeadroom:   maxPage+BaseFrameWorkMS+HeadroomMS <= FrameBudgetMS,
		OverBudgetCnt:  over,
		WireTotalBytes: wireTotal,
		NegotiationRTT: 1, StatusRTT: 1,
		ControlRTT:  2,
		BridgeCalls: n + 2,
		HopWallMS:   round3(float64(n+2) * BridgeHopRTTMS),
		JankFrames:  jank, JankShare: round4(float64(jank) / float64(trace)),
	}
	return p
}

// BaselinePoint 构造不分片整包基线（一片 = 整个数组）。
func BaselinePoint(corpus []Record, corpusBytes int) *Point {
	b, _ := json.Marshal(corpus)
	if len(b) != corpusBytes {
		corpusBytes = len(b)
	}
	reps := 5
	goEnc := timeAvg(reps, func() { _, _ = json.Marshal(corpus) })
	goDec := timeAvg(reps, func() { var x []Record; _ = json.Unmarshal(b, &x) })
	goEncTotal := medianRound(5, func() { _, _ = json.Marshal(corpus) })
	goDecTotal := medianRound(5, func() { var x []Record; _ = json.Unmarshal(b, &x) })
	d := FieldBlockMS
	jank := JankFramesPaced([]float64{d})
	trace := TraceFrames()
	tid := "t-report-0000000000000001"
	wire := NewDataFrame(tid, 0, 1, b).WireSize()
	return &Point{
		ChunkBytes: corpusBytes, Label: "baseline-整包不分片", Batches: 1,
		MinBatchBytes: corpusBytes, MaxBatchBytes: corpusBytes, AvgBatchBytes: float64(corpusBytes),
		MinRecords: CorpusSize, MaxRecords: CorpusSize,
		GoEncodeMaxMS: round3(goEnc), GoDecodeMaxMS: round3(goDec),
		GoEncodeTotalMS: round3(goEncTotal), GoDecodeTotalMS: round3(goDecTotal),
		PageSliceMaxMS: d, PageSliceAvgMS: d,
		FitsFrame: false, WithHeadroom: false, OverBudgetCnt: 1,
		WireTotalBytes: wire, NegotiationRTT: 0, StatusRTT: 0, ControlRTT: 0,
		BridgeCalls: 1, HopWallMS: round3(BridgeHopRTTMS),
		JankFrames: jank, JankShare: round4(float64(jank) / float64(trace)),
	}
}

// RunSweep 跑基线 + 网格扫描并给出推荐区间。
func RunSweep() *SweepResult {
	corpus := Corpus()
	corpusBytes := 0
	if b, err := json.Marshal(corpus); err == nil {
		corpusBytes = len(b)
	}
	base := BaselinePoint(corpus, corpusBytes)
	grid := append([]int{}, SweepGrid...)
	if lc := LegacyChunkBytes(); !containsInt(grid, lc) {
		grid = append(grid, lc)
		sort.Ints(grid)
	}
	pts := make([]Point, 0, len(grid))
	for _, c := range grid {
		label := "grid"
		if c == LegacyChunkBytes() {
			label = "legacy-fixed"
		}
		pts = append(pts, evaluatePoint(corpus, corpusBytes, c, label))
	}
	res := &SweepResult{
		CorpusBytes: corpusBytes, CorpusCount: CorpusSize,
		TraceFrames: TraceFrames(), Baseline: base, Points: pts,
		LegacyChunk: LegacyChunkBytes(),
	}
	res.Band = recommendBand(res)
	return res
}

func containsInt(xs []int, x int) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// recommendBand 从扫描曲线定区间：
// 上沿 = 满足“帧预算+常规工作+余量”的最大网格档（主线程不卡的硬约束）；
// 下沿 = 桥调用数 ≤ MaxHappyBridgeCalls 的最小网格档（往返/开销约束）；
// 中枢默认 8KiB（若它落在区间内）。
func recommendBand(s *SweepResult) *Band {
	var hi *Point
	for i := range s.Points {
		p := &s.Points[i]
		if p.WithHeadroom && p.ChunkBytes <= MaxChunkBytes {
			hi = p // 网格升序，最后一个满足的即上沿
		}
	}
	var lo *Point
	for i := range s.Points {
		p := &s.Points[i]
		if p.BridgeCalls <= MaxHappyBridgeCalls {
			lo = p // 第一个满足调用预算的即下沿
			break
		}
	}
	if lo == nil {
		lo = &s.Points[len(s.Points)-1]
	}
	if hi == nil || hi.ChunkBytes < lo.ChunkBytes {
		// 网格内没有同时满足两端约束的档：以帧预算上沿为准收紧。
		hi = lo
	}
	def := DefaultWantBytes
	defPt := lo
	for i := range s.Points {
		if s.Points[i].ChunkBytes == DefaultWantBytes {
			defPt = &s.Points[i]
		}
	}
	if def < lo.ChunkBytes || def > hi.ChunkBytes {
		def = defPt.ChunkBytes
	}
	reason := fmtReason(lo, hi, defPt)
	return &Band{
		LoBytes: lo.ChunkBytes, HiBytes: hi.ChunkBytes, DefaultBytes: def,
		LoRecords: lo.MaxRecords, HiRecords: hi.MaxRecords, DefaultRecords: defPt.MaxRecords,
		LoBridgeCalls: lo.BridgeCalls, HiBridgeCalls: hi.BridgeCalls,
		Reason: reason,
	}
}

func fmtReason(lo, hi, def *Point) string {
	return "上沿受 60Hz 帧预算约束：最大单片页面桥接序列化耗时 + 3ms 常规工作 + 3ms 相位余量 ≤ 16.67ms；" +
		"下沿受桥接往返开销约束：零丢包全新协商下总桥调用 = 片数+2 ≤ 1024（按 2ms/次估串行过桥 ≤ ~2s）。" +
		"中枢取 8KiB 档（最大单片页面模型耗时约 " + fmt.Sprintf("%.2f", def.PageSliceMaxMS) +
		"ms，约 " + itoa(def.MaxRecords) + " 条/片，总调用 " + itoa(def.BridgeCalls) + " 次，估串行过桥 " +
		fmt.Sprintf("%.0f", def.HopWallMS) + "ms）。"
}

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }
func round4(v float64) float64 { return math.Round(v*10000) / 10000 }

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [12]byte
	p := len(b)
	for n > 0 {
		p--
		b[p] = byte('0' + n%10)
		n /= 10
	}
	return string(b[p:])
}
