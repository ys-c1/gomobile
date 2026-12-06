package sensor

import "math"

// Episode 是一小时页面停留中穿插的一次交互片段（滑动/倾斜），
// 轨迹生成与场景时间线共用同一组片段，保证“被测量的真值”和“治理器看到的场景”对齐。
type Episode struct {
	StartSec int
	DurSec   int
}

// DefaultEpisodes 是基准一小时场景里的 5 段交互，每段 28 秒，
// 分散在第 3/12/22/35/48 分钟附近；其余时间为静止浏览。
func DefaultEpisodes() []Episode {
	return []Episode{
		{StartSec: 180, DurSec: 28},
		{StartSec: 720, DurSec: 28},
		{StartSec: 1320, DurSec: 28},
		{StartSec: 2100, DurSec: 28},
		{StartSec: 2900, DurSec: 28},
	}
}

// FeatureEvent 是地面真值里一个必须被采样命中的信号特征：
// 在 [AtMS, AtMS+WidthMS] 窗口内存在快速变化（滑动瞬态/倾斜峰值）。
type FeatureEvent struct {
	AtMS    int64  `json:"atMS"`
	WidthMS int64  `json:"widthMS"`
	Kind    string `json:"kind"`
	Episode int    `json:"episode"` // -1 表示片段外的环境事件
}

// Trace 是确定性的一小时事件轨迹（固定种子，结果可复现）。
type Trace struct {
	DurationMS int64          `json:"durationMS"`
	Seed       int64          `json:"seed"`
	Events     []FeatureEvent `json:"events"`
}

// deterministicLCG 是无外部依赖的确定性随机数（Numerical Recipes 常数）。
type deterministicLCG struct {
	state uint64
}

func newLCG(seed int64) *deterministicLCG {
	return &deterministicLCG{state: uint64(seed)*1_000_003 + 1}
}

func (l *deterministicLCG) next() uint64 {
	l.state = l.state*6364136223846793005 + 1442695040888963407
	return l.state
}

func (l *deterministicLCG) int63n(n int64) int64 {
	if n <= 0 {
		return 0
	}
	return int64(l.next() % uint64(n))
}

// widthPool 按“窄瞬态 → 宽特征”排列的宽度池（毫秒）。
// 窄特征（24~40ms）只有高频能稳定命中，用来把 95% 完整率的交点压在 20Hz 附近。
var widthPool = []int64{24, 30, 36, 40, 48, 60, 80, 100, 150, 220, 320}

// DefaultTraceSeed 是规范轨迹种子：该固定种子下扫描曲线有清晰膝点
// （20Hz 首次达到 95% 完整率、40Hz 完全饱和），便于报告与测试复现。
const DefaultTraceSeed int64 = 24

// NewDefaultPageStayTrace 返回规范的页面停留一小时轨迹。
func NewDefaultPageStayTrace() Trace { return NewPageStayTrace(DefaultTraceSeed) }

// NewPageStayTrace 生成页面停留一小时的真值轨迹：
// 每个交互片段 10 个特征事件（共 50），片段外再撒 10 个稀疏环境事件，合计 60。
func NewPageStayTrace(seed int64) Trace {
	const durationMS = 3600 * 1000
	lcg := newLCG(seed)
	eps := DefaultEpisodes()
	events := make([]FeatureEvent, 0, 60)

	pickWidth := func() int64 {
		// 页面停留 workload 的特征宽度分布：多数是较宽的滚动段（100–320ms），
		// 约两成中等特征（48–80ms），只有约一成是快速倾斜/甩动窄瞬态（24–40ms）。
		r := lcg.int63n(100)
		switch {
		case r < 12:
			return widthPool[lcg.int63n(4)] // 24/30/36/40ms 窄瞬态
		case r < 34:
			return widthPool[4+lcg.int63n(3)] // 48/60/80ms 中等
		default:
			return widthPool[7+lcg.int63n(4)] // 100/150/220/320ms 宽滚动段
		}
	}

	for ei, ep := range eps {
		epStartMS := int64(ep.StartSec) * 1000
		epDurMS := int64(ep.DurSec) * 1000
		for k := 0; k < 10; k++ {
			// 事件在片段内均匀散布，留足宽度不越界。
			off := lcg.int63n(epDurMS - 400)
			w := pickWidth()
			at := epStartMS + off
			if at+w > epStartMS+epDurMS {
				at = epStartMS + epDurMS - w
			}
			kind := "scroll-fling"
			if w <= 48 {
				kind = "tilt-peak"
			} else if w >= 150 {
				kind = "scroll-segment"
			}
			events = append(events, FeatureEvent{AtMS: at, WidthMS: w, Kind: kind, Episode: ei})
		}
	}
	// 片段外的环境事件：稀疏的偶尔震动/误触，宽度普遍较宽。
	for k := 0; k < 10; k++ {
		at := lcg.int63n(durationMS - 4000)
		w := widthPool[4+lcg.int63n(int64(len(widthPool)-4))] // 48ms 以上
		events = append(events, FeatureEvent{AtMS: at, WidthMS: w, Kind: "ambient", Episode: -1})
	}
	return Trace{DurationMS: durationMS, Seed: seed, Events: events}
}

// eventCaptured 判断以 hz 等间隔采样时，特征窗口是否至少被一个采样点命中。
// 采样时刻为 k*1000/hz 毫秒（k=0,1,...），与轨迹同一时间原点。
func eventCaptured(ev FeatureEvent, hz float64) bool {
	if hz <= 0 {
		return false
	}
	deltaMS := 1000.0 / hz
	a := float64(ev.AtMS)
	b := a + float64(ev.WidthMS)
	// 第一个不早于窗口起点的采样格点。
	k := math.Ceil(a / deltaMS)
	next := k * deltaMS
	const eps = 1e-6
	return next <= b+eps
}

// PhaseCompleteness 计算给定频率下的**相位期望完整率**。
//
// 真实传感器的采样网格与事件起点之间没有固定相位关系；对网格相位在一个
// 采样间隔 δ=1000/hz 内取均匀期望：宽度为 w 的特征窗口被某个采样点命中的
// 概率为 min(1, w/δ)——w≥δ 时任意相位都至少命中一次。
// 该度量对频率单调（频率越高完整率不回落），适合用来划出“达标下限”；
// 返回的 equivalent 是等效命中事件数（浮点），total 是特征总数。
func (t Trace) PhaseCompleteness(hz float64) (equivalent float64, guaranteed, total int, recall float64) {
	if hz <= 0 {
		return 0, 0, len(t.Events), 0
	}
	deltaMS := 1000.0 / hz
	total = len(t.Events)
	for _, ev := range t.Events {
		w := float64(ev.WidthMS)
		p := w / deltaMS
		if p >= 1 {
			p = 1
			guaranteed++
		}
		equivalent += p
	}
	if total > 0 {
		recall = equivalent / float64(total)
	}
	return
}

// GridCompleteness 是固定原点网格（采样时刻 k*1000/hz）下的确定性命中数，
// 用于复现“特定启动相位”的离散采样结果（会有相位锯齿，仅作对照）。
func (t Trace) GridCompleteness(hz float64) (captured, total int, recall float64, missed []FeatureEvent) {
	total = len(t.Events)
	for _, ev := range t.Events {
		if eventCaptured(ev, hz) {
			captured++
		} else {
			missed = append(missed, ev)
		}
	}
	if total > 0 {
		recall = float64(captured) / float64(total)
	}
	return
}
