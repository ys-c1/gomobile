package offline

import "testing"

func TestPushDedupAndDrain(t *testing.T) {
	q := New()
	if !q.Push(Op{ID: "1", Kind: "like"}) {
		t.Fatal("首次应入队")
	}
	if q.Push(Op{ID: "1", Kind: "like"}) {
		t.Fatal("重复应拒绝")
	}
	_ = q.Push(Op{ID: "2", Kind: "like"})
	if got := q.Drain(1); len(got) != 1 || got[0].ID != "1" {
		t.Fatalf("出队顺序不对：%v", got)
	}
	if q.Len() != 1 {
		t.Fatalf("剩余应为 1，实为 %d", q.Len())
	}
}

func TestMergeConflict(t *testing.T) {
	a := Op{ID: "1", Payload: "x", At: 1}
	b := Op{ID: "1", Payload: "y", At: 2}
	got, conflict := Merge(a, b)
	if !conflict || got.Payload != "y" {
		t.Fatalf("应冲突并保留较晚的：%v %v", got, conflict)
	}
	if _, conflict := Merge(a, Op{ID: "1", Payload: "x", At: 9}); conflict {
		t.Fatal("同载荷不算冲突")
	}
	if _, conflict := Merge(a, Op{ID: "2"}); conflict {
		t.Fatal("不同 ID 不应合并")
	}
}
