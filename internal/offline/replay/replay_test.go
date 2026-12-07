package replay

import (
	"testing"

	"gomobile/internal/offline"
)

func TestDatasetSlotBalance(t *testing.T) {
	totals := SlotShape{}
	for _, s := range Scenarios() {
		shape := ShapeOf(s)
		got := 0
		for _, n := range shape {
			got += n
		}
		if got != offline.FieldCount {
			t.Fatalf("场景 %s 槽位合计应为 %d，实为 %d", s.Name, offline.FieldCount, got)
		}
		for k, n := range shape {
			totals[k] += n
		}
	}
	// 18 场景 × 6 槽 = 108：单边 36（A/B 各 18）、真冲突 9、同向 63、未改 0。
	want := SlotShape{
		SlotAOnly: 18, SlotBOnly: 18, SlotBothDiff: 9, SlotBothSame: 63, SlotUnchanged: 0,
	}
	for k, n := range want {
		if totals[k] != n {
			t.Fatalf("槽位形态 %s 期望 %d，实为 %d（全量：%v）", k, n, totals[k], totals)
		}
	}
}

func TestWholeRecordLWWLosesOneThird(t *testing.T) {
	r, err := Run(nil, Scenarios())
	if err != nil {
		t.Fatal(err)
	}
	if r.TotalSlots != 108 {
		t.Fatalf("字段槽总数应为 108（18 场景 × 6 字段），实为 %d", r.TotalSlots)
	}
	if r.LWWLostTotal != 36 {
		t.Fatalf("整条 LWW 误覆盖槽数应为 36，实为 %d", r.LWWLostTotal)
	}
	if r.LWWLostPercent < 33.3 || r.LWWLostPercent > 33.4 {
		t.Fatalf("误覆盖占比应为 33.33%%，实为 %.2f%%", r.LWWLostPercent)
	}

	// 6 个纯单边场景各丢 6 槽；其余 12 个双改场景零误覆盖。
	for _, st := range r.Stats {
		switch {
		case st.Shape[SlotAOnly] == 6 || st.Shape[SlotBOnly] == 6:
			if st.LWWLost != 6 {
				t.Fatalf("纯单边场景 %s 应误覆盖 6 槽，实为 %d", st.Scenario.Name, st.LWWLost)
			}
		default:
			if st.LWWLost != 0 {
				t.Fatalf("双改场景 %s 不应有单边误覆盖，实为 %d", st.Scenario.Name, st.LWWLost)
			}
		}
	}
}

func TestFieldMergeConflictCountAndNoSilentLoss(t *testing.T) {
	eng := offline.NewEngine(nil)
	r, err := Run(eng, Scenarios())
	if err != nil {
		t.Fatal(err)
	}
	// 按 P0>P1>P2>P3>P4 的顺序合并：真冲突只来自双方异改槽，S16/S17 各 4 条 + S18 1 条 = 9。
	if r.ConflictTotal != 9 {
		t.Fatalf("字段级冲突条数应为 9，实为 %d", r.ConflictTotal)
	}
	if got := len(eng.PendingConflicts()); got != 9 {
		t.Fatalf("待裁决冲突应挂起 9 条，实为 %d", got)
	}

	// 单边修改的 36 个槽必须各自保留，字段级合并零误覆盖。
	for _, st := range r.Stats {
		switch st.Scenario.Name {
		case "S16-四冲突两同向", "S17-四冲突两同向":
			if st.Conflicts != 4 {
				t.Fatalf("%s 应有 4 条冲突，实为 %d", st.Scenario.Name, st.Conflicts)
			}
			if st.Shape[SlotBothSame] != 2 {
				t.Fatalf("%s 应另有 2 个同向修改槽，实为 %v", st.Scenario.Name, st.Shape)
			}
		case "S18-五同向加一冲突":
			if st.Conflicts != 1 {
				t.Fatalf("S18 应有 1 条冲突，实为 %d", st.Conflicts)
			}
			if st.Shape[SlotBothSame] != 5 {
				t.Fatalf("S18 应有 5 个同向修改槽，实为 %v", st.Shape)
			}
		}
	}

	// 抽查 S1：A 单边改的标题在字段级结果里必须活着，尽管 B 的整条时间戳更晚。
	s1 := Scenarios()[0]
	res, err := FieldMerge(offline.NewEngine(nil), s1)
	if err != nil {
		t.Fatal(err)
	}
	merged := offline.MemoOf(s1.Name, res.Merged)
	if merged.Title != altA[0] {
		t.Fatalf("P1 单边修改被误伤，标题实为 %q", merged.Title)
	}
	if len(res.Conflicts) != 0 {
		t.Fatalf("单边修改场景不应产生冲突，实为 %d 条", len(res.Conflicts))
	}
}
