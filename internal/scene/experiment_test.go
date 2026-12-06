package scene

import "testing"

func TestBaselineWhiteRateIsTwentyEight(t *testing.T) {
	reg, err := NewWorkloadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	wl := Workload()
	noRestore := RunNoRestore(reg, wl)
	if noRestore.White != 7 || noRestore.Sessions != 25 {
		t.Fatalf("不还原版本应有 7/25 白屏，实为 %d/%d", noRestore.White, noRestore.Sessions)
	}
	if got := noRestore.WhiteRate(); got != 0.28 {
		t.Fatalf("不还原版本白屏占比应为 0.28，实为 %v", got)
	}

	full := RunFull(reg, wl)
	if full.White != 0 {
		t.Fatalf("完整还原不应白屏：%d", full.White)
	}
	if full.Intact != full.Sessions {
		t.Fatalf("完整还原应全部保真：intact=%d/%d jump=%d form=%d back=%d",
			full.Intact, full.Sessions, full.Jumps, full.FormsLost, full.BackMismatch)
	}
	if full.BuildCalls != 47 || full.ReusedLayers != 9 || full.DuplicateBuilds != 0 {
		t.Fatalf("重建次数不对：calls=%d reused=%d dup=%d", full.BuildCalls, full.ReusedLayers, full.DuplicateBuilds)
	}
}

func TestDropStackEqualsNoRestore(t *testing.T) {
	reg, _ := NewWorkloadRegistry()
	wl := Workload()
	noRestore := RunNoRestore(reg, wl)
	dropped := RunAblation(reg, wl, FieldStack)
	if dropped.White != noRestore.White {
		t.Fatalf("缺导航栈与不还原等价：%d vs %d", dropped.White, noRestore.White)
	}
	if dropped.White != 7 {
		t.Fatalf("缺导航栈应有 7 次白屏，实为 %d", dropped.White)
	}
}

func TestAblationWhiteCounts(t *testing.T) {
	reg, _ := NewWorkloadRegistry()
	wl := Workload()
	want := map[Field]int{
		FieldRoute:  25, // 没有路由就建不出任何页面。
		FieldType:   25, // 没有类型无法分派重建。
		FieldKey:    4,  // tab/page 缺失，列表页内容错位。
		FieldScroll: 0,  // 栈还在，只是跳回顶部。
		FieldForm:   0,  // 栈还在，只是草稿为空。
	}
	for f, n := range want {
		got := RunAblation(reg, wl, f)
		if got.White != n {
			t.Fatalf("缺少 %s 字段应白屏 %d 次，实为 %d", f.Label(), n, got.White)
		}
	}
}

func TestScrollLossJumpsToTop(t *testing.T) {
	reg, _ := NewWorkloadRegistry()
	noScroll := RunNoScroll(reg, Workload())
	if noScroll.White != 0 {
		t.Fatalf("只还原栈不应白屏，实为 %d", noScroll.White)
	}
	if noScroll.Jumps != 15 {
		t.Fatalf("只还原栈应有 15 个会话跳回顶部，实为 %d", noScroll.Jumps)
	}
}

func TestSkipLayersBreaksBackChain(t *testing.T) {
	reg, _ := NewWorkloadRegistry()
	skip := RunSkipLayers(reg, Workload())
	if skip.White != 0 || skip.Jumps != 0 || skip.FormsLost != 0 {
		t.Fatalf("只建栈顶时栈顶内容仍对：white=%d jump=%d form=%d",
			skip.White, skip.Jumps, skip.FormsLost)
	}
	if skip.BackMismatch != 15 {
		t.Fatalf("跳层应有 15 个会话返回链不一致，实为 %d", skip.BackMismatch)
	}
}

func TestRestoreIsIdempotent(t *testing.T) {
	reg := newTestRegistry(t)
	s := sampleScene()
	raw1, err := Encode(s)
	if err != nil {
		t.Fatal(err)
	}
	host := &MemHost{}
	if _, err := reg.Restore(s, host); err != nil {
		t.Fatal(err)
	}
	raw2, err := Encode(s)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw1) != string(raw2) {
		t.Fatalf("还原不应改动现场：\n%s\n%s", raw1, raw2)
	}
}
