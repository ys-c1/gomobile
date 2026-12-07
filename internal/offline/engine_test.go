package offline

import "testing"

func snap(m Memo, src string, at int64) Snapshot { return SnapshotOf(m, src, at) }

func baseForTest() Memo {
	return Memo{
		ID: "m1", Title: "t0", Content: "c0", Tags: "g0",
		Color: "blue", Pinned: "0", RemindAt: "r0",
	}
}

// 逐字段构造一次覆盖四个优先级档位的合并。
func TestMergePriorityTiers(t *testing.T) {
	base := baseForTest()
	a, b := base, base

	// title：只 A 改 → P1 单边
	a.Title = "ta"
	// content：只 B 改 → P1 单边
	b.Content = "cb"
	// tags：两边改成相同值 → P2 同向
	a.Tags, b.Tags = "same", "same"
	// color：两边异改且 B 字段时间更晚 → P3 临时取 B，挂冲突
	a.Color, b.Color = "red", "green"
	// pinned：两边异改且 A 字段时间更晚 → P3 临时取 A，挂冲突
	a.Pinned, b.Pinned = "1", "2"
	// remind_at：都没动 → P4 基线

	snapA, snapB := snap(a, SrcA, 100), snap(b, SrcB, 200)
	snapB[FieldPinned] = FieldVer{Value: "2", Src: SrcB, AtMS: 50} // 该字段 A(100) 更晚

	eng := NewEngine(nil)
	res, err := eng.Merge(Options{
		MemoID: "m1",
		Base:   snap(base, SrcBase, 0),
		A:      snapA,
		B:      snapB,
	})
	if err != nil {
		t.Fatal(err)
	}
	merged := MemoOf("m1", res.Merged)

	if merged.Title != "ta" || res.Merged[FieldTitle].Src != SrcA {
		t.Fatalf("P1 单边 A 失败：%+v", merged.Title)
	}
	if merged.Content != "cb" || res.Merged[FieldContent].Src != SrcB {
		t.Fatalf("P1 单边 B 失败：%+v", merged.Content)
	}
	if merged.Tags != "same" || res.Merged[FieldTags].Src != SrcA+"+"+SrcB {
		t.Fatalf("P2 同向合并失败：%+v", res.Merged[FieldTags])
	}
	if merged.Color != "green" || res.Merged[FieldColor].Src != SrcB {
		t.Fatalf("P3 应临时取更晚的 B：%+v", res.Merged[FieldColor])
	}
	if merged.Pinned != "1" || res.Merged[FieldPinned].Src != SrcA {
		t.Fatalf("P3 应临时取更晚的 A：%+v", res.Merged[FieldPinned])
	}
	if merged.RemindAt != "r0" || res.Merged[FieldRemindAt].Src != SrcBase {
		t.Fatalf("P4 基线失败：%+v", res.Merged[FieldRemindAt])
	}
	if len(res.Conflicts) != 2 {
		t.Fatalf("应产生 2 条真冲突，实为 %d", len(res.Conflicts))
	}

	// 审计里每个字段都有记录，且优先级档位齐全。
	gotTiers := map[Priority]bool{}
	for _, e := range eng.Journal().ByMemo("m1") {
		gotTiers[e.Priority] = true
		if e.WinnerSrc == "" && e.Priority != P4Base {
			t.Fatalf("非基线条目必须记录来源设备：%+v", e)
		}
	}
	for _, p := range []Priority{P1SingleSide, P2SameChange, P3LatestWins, P4Base} {
		if !gotTiers[p] {
			t.Fatalf("审计缺少优先级档位 %s", p)
		}
	}
}

func TestUserSolveConflictBecomesP0(t *testing.T) {
	base := baseForTest()
	a, b := base, base
	a.Color, b.Color = "red", "green"

	eng := NewEngine(nil)
	res, err := eng.Merge(Options{
		MemoID: "m1", Base: snap(base, SrcBase, 0),
		A: snap(a, SrcA, 100), B: snap(b, SrcB, 200),
	})
	if err != nil || len(res.Conflicts) != 1 {
		t.Fatalf("合并准备失败：err=%v conflicts=%d", err, len(res.Conflicts))
	}
	c := res.Conflicts[0]
	if c.Field != FieldColor || !contains(eng.PendingConflicts(), c.ID) {
		t.Fatal("冲突未正确挂起")
	}

	// 用户在页面上选 A（时间更早的一方），P0 必须推翻 P3 的临时兜底。
	if _, err := eng.Solve(c.ID, SrcA, ""); err != nil {
		t.Fatal(err)
	}
	got, ok := eng.Conflict(c.ID)
	if !ok || !got.Resolved || got.Chosen != "red" || got.ChosenBy != SrcUser {
		t.Fatalf("裁决状态不对：%+v", got)
	}
	if len(eng.PendingConflicts()) != 0 {
		t.Fatal("裁决后不应再有未决冲突")
	}

	// 审计末两条应呈现"B 先按 P3 临时覆盖 A，用户再按 P0 改判 A"的完整链路。
	entries := eng.Journal().ByMemo("m1")
	last := entries[len(entries)-1]
	if last.Priority != P0UserChoice || last.WinnerSrc != SrcA || last.WinnerVal != "red" ||
		last.LoserSrc != SrcB || last.LoserVal != "green" || last.ConflictID != c.ID {
		t.Fatalf("P0 审计记录不对：%+v", last)
	}

	// 重复裁决必须被拒绝。
	if _, err := eng.Solve(c.ID, SrcB, ""); err == nil {
		t.Fatal("已裁决冲突不应允许二次选择")
	}
}

func TestUserSolveCustomValue(t *testing.T) {
	base := baseForTest()
	a, b := base, base
	a.Title, b.Title = "x", "y"
	eng := NewEngine(nil)
	res, _ := eng.Merge(Options{
		MemoID: "m1", Base: snap(base, SrcBase, 0),
		A: snap(a, SrcA, 1), B: snap(b, SrcB, 2),
	})
	if _, err := eng.Solve(res.Conflicts[0].ID, SrcUser, "z"); err != nil {
		t.Fatal(err)
	}
	got, _ := eng.Conflict(res.Conflicts[0].ID)
	if got.Chosen != "z" || got.ChosenBy != SrcUser {
		t.Fatalf("自定义裁决失败：%+v", got)
	}
	if _, err := eng.Solve("m1#title", SrcUser, ""); err == nil {
		t.Fatal("空自定义值应报错")
	}
}

func TestMergeRejectsBadInput(t *testing.T) {
	eng := NewEngine(nil)
	if _, err := eng.Merge(Options{MemoID: ""}); err == nil {
		t.Fatal("空 MemoID 应报错")
	}
	if _, err := eng.Solve("nope", SrcA, ""); err == nil {
		t.Fatal("不存在的冲突应报错")
	}
}

func TestMemoFieldAccessors(t *testing.T) {
	m := baseForTest()
	if v, _ := m.Field(FieldColor); v != "blue" {
		t.Fatalf("Field 取值不对：%s", v)
	}
	m2, err := m.WithField(FieldColor, "red")
	if err != nil || m2.Color != "red" || m.Color != "blue" {
		t.Fatalf("WithField 副本语义不对：%+v", m2)
	}
	if _, err := m.WithField("ghost", "x"); err == nil {
		t.Fatal("未知字段应报错")
	}
	if _, err := m.Field("ghost"); err == nil {
		t.Fatal("未知字段应报错")
	}
}

func contains(list []*Conflict, id string) bool {
	for _, c := range list {
		if c.ID == id {
			return true
		}
	}
	return false
}
