// Package replay 用固定数据集并排回放两种合并策略：
//
//   - 按时间（整条 LWW）：同步后整条备忘取时间较晚者，即线上现网行为；
//   - 按字段（offline.Engine）：字段粒度裁决，真冲突弹给用户选。
//
// 数据集是 18 条"两台设备同时编辑同一条备忘"的场景，每场景 6 个字段，共 108 个字段槽。
// 槽位按分叉后的修改形态配平为：单边 36（仅 A 改 18、仅 B 改 18）、双方同改 63、双方异改 9。
// 整条 LWW 只吞"单边修改"：6 个纯单边场景各丢 6 槽，共 36 槽，
// 误覆盖占比 36/108 = 33.33%（三成三），可断言、可复跑。
package replay

import (
	"fmt"

	"gomobile/internal/offline"
)

// Scenario 是一个两台设备同改一条备忘的回放场景。
type Scenario struct {
	Name string
	Base offline.Memo
	A    offline.Memo // 设备 A 分叉后的版本
	B    offline.Memo // 设备 B 分叉后的版本
	AtA  int64        // A 端整包最后修改时间（毫秒），决定整条 LWW 胜负
	AtB  int64        // B 端整包最后修改时间（毫秒）
	// FieldAtA / FieldAtB 是字段级修改时间，缺省回落到整包时间；
	// 整包时间相同的双改场景靠它保留 P3 裁决所需的字段先后。
	FieldAtA map[string]int64
	FieldAtB map[string]int64
}

// 槽位形态：相对共同基线，每个字段属于哪一类。
const (
	SlotUnchanged = "未改"
	SlotAOnly     = "仅A改"
	SlotBOnly     = "仅B改"
	SlotBothDiff  = "双方异改" // 真冲突
	SlotBothSame  = "双方同改"
)

// SlotShape 统计一个场景里各形态的字段槽数。
type SlotShape map[string]int

// ShapeOf 对场景逐字段分类。
func ShapeOf(s Scenario) SlotShape {
	shape := SlotShape{}
	for _, f := range offline.Fields {
		bv, _ := s.Base.Field(f)
		av, _ := s.A.Field(f)
		bvv, _ := s.B.Field(f)
		aChanged, bChanged := av != bv, bvv != bv
		switch {
		case !aChanged && !bChanged:
			shape[SlotUnchanged]++
		case aChanged && !bChanged:
			shape[SlotAOnly]++
		case !aChanged && bChanged:
			shape[SlotBOnly]++
		case av == bvv:
			shape[SlotBothSame]++
		default:
			shape[SlotBothDiff]++
		}
	}
	return shape
}

// WholeRecordLWW 是"按时间"版：整条取晚，返回胜出的备忘与落败方来源。
// 时间相等时约定 A 胜出（现网实现 offline.Merge 同样偏向先入参者）。
func WholeRecordLWW(s Scenario) (offline.Memo, string) {
	if s.AtB > s.AtA {
		return s.B, offline.SrcB
	}
	return s.A, offline.SrcA
}

// LostSlots 统计整条 LWW 下被静默误覆盖的字段槽。
//
// 误覆盖只统计"单边修改"：某台设备相对基线改了字段，而另一台根本没动过它，
// 整条替换却让这次修改蒸发——两台都改过的字段属于真分歧，走冲突流程，不计入误覆盖。
func LostSlots(s Scenario, winnerSrc string) int {
	loser, other := s.A, s.B
	if winnerSrc == offline.SrcA {
		loser, other = s.B, s.A
	}
	lost := 0
	for _, f := range offline.Fields {
		bv, _ := s.Base.Field(f)
		lv, _ := loser.Field(f)
		ov, _ := other.Field(f)
		if lv != bv && ov == bv { // 落败方改了、胜出方没动：单边修改被整条吞掉
			lost++
		}
	}
	return lost
}

// FieldMerge 跑"按字段"版，返回引擎结果便于核对冲突与审计。
func FieldMerge(eng *offline.Engine, s Scenario) (offline.MergeResult, error) {
	return eng.Merge(offline.Options{
		MemoID:   s.Name,
		Base:     offline.SnapshotOf(s.Base, offline.SrcBase, 0),
		A:        offline.SnapshotOf(s.A, offline.SrcA, s.AtA),
		B:        offline.SnapshotOf(s.B, offline.SrcB, s.AtB),
		FieldAtA: s.FieldAtA,
		FieldAtB: s.FieldAtB,
	})
}

// ScenarioStat 是单场景两版策略的对照结果。
type ScenarioStat struct {
	Scenario    Scenario
	Shape       SlotShape
	LWWSrc      string
	LWWLost     int // 整条 LWW 误覆盖槽数
	Conflicts   int // 字段级真冲突条数（需用户在页面选择）
	BothTouched int // 双方都改过的字段数（冲突 + 同向）
}

// Report 是全量回放汇总。
type Report struct {
	Stats []ScenarioStat

	TotalSlots     int // 字段槽总数 = 场景数 × 字段数
	LWWLostTotal   int // 整条 LWW 误覆盖总槽数
	LWWLostPercent float64
	ConflictTotal  int // 按优先级合并时的冲突总条数
	BothTouched    int
}

// Run 回放全部场景。eng 可为 nil（内部新建）。
func Run(eng *offline.Engine, scenarios []Scenario) (Report, error) {
	if eng == nil {
		eng = offline.NewEngine(nil)
	}
	r := Report{TotalSlots: len(scenarios) * offline.FieldCount}
	for _, s := range scenarios {
		winner, src := WholeRecordLWW(s)
		_ = winner
		lost := LostSlots(s, src)

		res, err := FieldMerge(eng, s)
		if err != nil {
			return Report{}, fmt.Errorf("场景 %s 合并失败: %w", s.Name, err)
		}
		shape := ShapeOf(s)
		r.Stats = append(r.Stats, ScenarioStat{
			Scenario: s, Shape: shape, LWWSrc: src, LWWLost: lost,
			Conflicts:   len(res.Conflicts),
			BothTouched: shape[SlotBothDiff] + shape[SlotBothSame],
		})
		r.LWWLostTotal += lost
		r.ConflictTotal += len(res.Conflicts)
		r.BothTouched += shape[SlotBothDiff] + shape[SlotBothSame]
	}
	if r.TotalSlots > 0 {
		r.LWWLostPercent = float64(r.LWWLostTotal) / float64(r.TotalSlots) * 100
	}
	return r, nil
}
