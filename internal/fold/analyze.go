package fold

import "time"

// Burst 表示一个真实事件的一次爆发：同一 Key 下连续到达的 N 条通知。
// 输入的 Burst 按时间顺序排列，同一 Key 的多次爆发各自独立成段。
type Burst struct {
	Key string
	N   int
	At  time.Time
}

// Report 是固定阈值 window 下对事件流的核对结果。
type Report struct {
	Window            time.Duration
	Events            int     // 真实事件数（Burst 数）
	Notifications     int     // 原始通知总数，即未读真值
	Rows              int     // 折叠后展示条数（组数）
	RepeatedInterrupt int     // 重复打扰次数：同一事件被拆成多条产生的多余打扰
	SplitEvents       int     // 被拆散的事件数
	SwallowedEvents   int     // 被并吞的不同事件数
	MergedPairs       int     // 跨事件混并的次数
	InferErrorRate    float64 // 按折叠条数推断未读时，展示行级读数错误占比
	UnreadDeviation   int     // 推断值相对未读真值的绝对偏差；独立字段方案恒为 0
}

// Evaluate 在固定阈值下回放事件流，核对两端指标。
//
// step 是同一 Burst 内相邻两条通知的固定间隔（事件内间隔）；
// 不同 Burst 的 At 之差即事件间间隔。Report 同时给出
// “未读独立字段”与“按折叠条数推断”两种计数口径的偏差。
func Evaluate(bs []Burst, window, step time.Duration) Report {
	r := Report{Window: window, Events: len(bs)}

	type meta struct {
		key string
		at  time.Time
		bid int
	}
	items := make([]meta, 0)
	for bi, b := range bs {
		r.Notifications += b.N
		for k := 0; k < b.N; k++ {
			items = append(items, meta{key: b.Key, at: b.At.Add(time.Duration(k) * step), bid: bi})
		}
	}

	// 与 Folder.Push 相同的分组规则，额外记录每组并入了哪些事件。
	type grp struct {
		bids map[int]bool
	}
	groups := make([]grp, 0)
	lastAt := map[string]time.Time{}
	lastGroup := map[string]int{}
	for _, it := range items {
		idx, ok := lastGroup[it.key]
		if !ok || it.at.Sub(lastAt[it.key]) > window {
			groups = append(groups, grp{bids: map[int]bool{it.bid: true}})
			lastGroup[it.key] = len(groups) - 1
		} else {
			groups[idx].bids[it.bid] = true
		}
		lastAt[it.key] = it.at
	}
	r.Rows = len(groups)

	// 事件 -> 落入的组数；大于 1 即被拆条。
	groupCountOfEvent := map[int]int{}
	for _, g := range groups {
		switch len(g.bids) {
		case 1:
			for bid := range g.bids {
				groupCountOfEvent[bid]++
			}
		default:
			r.MergedPairs += len(g.bids) - 1
			r.SwallowedEvents += len(g.bids) - 1
			for bid := range g.bids {
				groupCountOfEvent[bid]++
			}
		}
	}
	for bid := range bs {
		if c := groupCountOfEvent[bid]; c > 1 {
			r.SplitEvents++
			r.RepeatedInterrupt += c - 1
		}
	}

	// 行级读数错误：单行对应单个多通知事件时，折叠条数（1）与未读真值（N）不符。
	wrongRows := 0
	for _, g := range groups {
		if len(g.bids) != 1 {
			continue
		}
		for bid := range g.bids {
			if bs[bid].N > 1 {
				wrongRows++
			}
		}
	}
	if r.Rows > 0 {
		r.InferErrorRate = float64(wrongRows) / float64(r.Rows)
	}
	// 独立未读字段恒等于通知总数（偏差 0）；推断口径用展示行数，偏差即两者之差。
	r.UnreadDeviation = r.Notifications - r.Rows
	return r
}

// Bounds 划出折叠阈值 T 的取值区间。
//
// 事件内相邻通知间隔都是 step，下界 A = step（T >= A 才不拆条）。
// 上界 B 取同键相邻两次事件的“末条到首条”间隔的最小值
// （T < B 才不混并），与 Evaluate 展开后的实际判定一致。
// bounded 为 false 表示事件流中没有同键复现事件，上界无约束；
// feasible 为 false 表示 A >= B、区间为空：两类间隔重叠，
// 不存在能同时做到“不拆条”和“不混并”的阈值。
func Bounds(bs []Burst, step time.Duration) (lower, upper time.Duration, bounded, feasible bool) {
	haveA := false
	for _, b := range bs {
		if b.N >= 2 && (!haveA || step > lower) {
			lower, haveA = step, true
		}
	}
	haveB := false
	last := map[string]Burst{} // 每个 Key 最近一次事件，异键穿插不打断同键间隔
	for _, b := range bs {
		if prev, ok := last[b.Key]; ok {
			prevLast := prev.At.Add(time.Duration(prev.N-1) * step)
			d := b.At.Sub(prevLast)
			if !haveB || d < upper {
				upper, haveB = d, true
			}
		}
		last[b.Key] = b
	}
	bounded = haveB
	feasible = !haveB || lower < upper
	return lower, upper, bounded, feasible
}
