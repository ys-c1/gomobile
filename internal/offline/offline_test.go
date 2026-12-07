package offline

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func timeAfter(d int) <-chan time.Time { return time.After(time.Duration(d) * time.Millisecond) }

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

func TestSeqIsPerEntityAndAutoIncrements(t *testing.T) {
	q := New()
	q.Push(Op{ID: "a1", Kind: "like", Entity: "post-1"})
	q.Push(Op{ID: "b1", Kind: "like", Entity: "post-2"})
	q.Push(Op{ID: "a2", Kind: "unlike", Entity: "post-1"})
	if q.NextSeq("post-1") != 2 || q.NextSeq("post-2") != 1 {
		t.Fatalf("序号应各自递增：post-1=%d post-2=%d", q.NextSeq("post-1"), q.NextSeq("post-2"))
	}
	// 显式序号可以补传比 next 小的（例如 P2 的记录先落盘、P1 的记录后落盘）。
	if !q.Push(Op{ID: "a3", Kind: "like", Entity: "post-1", Seq: 3}) {
		t.Fatal("水线以上的显式序号应接受")
	}
	if q.Push(Op{ID: "a4", Kind: "like", Entity: "post-1", Seq: 3}) {
		t.Fatal("重复序号应拒绝")
	}
}

// 同一实体的操作按 Seq 重放，即使入队顺序、时间戳都与序号相反。
func TestReadyIsBySeqNotArrival(t *testing.T) {
	q := New()
	q.Push(Op{ID: "x9", Kind: "unlike", Entity: "p", Seq: 9, At: 20})
	q.Push(Op{ID: "x1", Kind: "like", Entity: "p", Seq: 1, At: 10})
	got := q.Ready(8)
	if len(got) != 1 || got[0].ID != "x1" {
		t.Fatalf("应先重放 Seq=1，实为 %v", got)
	}
}

// 复现用户场景：离线时先点赞、后取消；恢复后若按上传先后重放，终态错误。
//
// 同一批操作分别用两版上传器跑一遍：
//   - 不保序版：按上传通道的到达顺序提交，“取消”先到、“点赞”后到；
//   - 保序版：Queue.Replay 按本地 Seq 串行提交。
//
// 服务端终态正确的定义是“最后一次用户操作生效”，这里是“取消”。
func TestOrderingTerminalStateErrorCount(t *testing.T) {
	// 本地发生的顺序：R1 点赞(seq1)，R2 取消(seq2)。
	terminalErr := 0

	// 不保序：直接按通道到达顺序应用到服务端状态。
	server := "none"
	for _, kind := range []string{"unlike", "like"} {
		server = kind
	}
	if server != "unlike" {
		terminalErr++
	}

	// 保序：入队顺序故意与本地序号相反，重放仍必须按 Seq 走。
	q := New()
	q.Push(Op{ID: "R2", Kind: "unlike", Entity: "p", Seq: 2})
	q.Push(Op{ID: "R1", Kind: "like", Entity: "p", Seq: 1})
	var order []string
	server = "none"
	q.Replay(func(op Op) error {
		order = append(order, op.ID)
		server = op.Kind
		return nil
	})
	if server != "unlike" {
		terminalErr++
	}

	if terminalErr != 1 {
		t.Fatalf("期望不保序版 1 条终态错误、保序版 0 条，实际合计 %d", terminalErr)
	}
	if len(order) != 2 || order[0] != "R1" || order[1] != "R2" {
		t.Fatalf("保序重放顺序应为 [R1 R2]，实为 %v", order)
	}
}

// 批量化更极端的情形：同一实体多条操作入队顺序完全反过来，终态仍须正确。
func TestManyOpsReversedArrivalKeepsTerminalState(t *testing.T) {
	q := New()
	// 用户实际做了 odd 次切换，最后一条是 unlike(seq3)。
	q.Push(Op{ID: "o3", Kind: "unlike", Entity: "p", Seq: 3})
	q.Push(Op{ID: "o2", Kind: "like", Entity: "p", Seq: 2})
	q.Push(Op{ID: "o1", Kind: "like", Entity: "p", Seq: 1})
	var got []int64
	server := "none"
	q.Replay(func(op Op) error {
		got = append(got, op.Seq)
		server = op.Kind
		return nil
	})
	want := []int64{1, 2, 3}
	if len(got) != len(want) {
		t.Fatalf("重放条数：%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("重放序号应严格递增：%v", got)
		}
	}
	if server != "unlike" {
		t.Fatalf("终态应为 unlike（与入队顺序无关），实为 %q", server)
	}
}

// 跨实体可并行：单轮里多个实体的队首同时上传。
func TestEntitiesRunInParallel(t *testing.T) {
	q := NewWithLimits(64, 8)
	const n = 6
	for i := 0; i < n; i++ {
		q.Push(Op{ID: fmt.Sprintf("op%d", i), Kind: "like", Entity: fmt.Sprintf("p%d", i)})
	}
	release := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	inFlight, peak := 0, 0
	st := q.Replay(func(op Op) error {
		mu.Lock()
		inFlight++
		if inFlight > peak {
			peak = inFlight
		}
		if peak >= 2 {
			once.Do(func() { close(release) })
		}
		mu.Unlock()
		select {
		case <-release:
		default:
			// 没有出现并行时给出短暂等待，避免死锁；测试会因 peak<2 失败。
			select {
			case <-release:
			case <-timeAfter(50):
			}
		}
		return nil
	})
	if st.Acked != n {
		t.Fatalf("应全部确认，实为 %d", st.Acked)
	}
	if peak < 2 {
		t.Fatalf("跨实体应并行，峰值在途=%d", peak)
	}
}

// 同一实体绝不并行，且前一条失败会阻塞该实体后续操作，但不阻塞其他实体。
func TestSameEntitySerialAndFailureIsolation(t *testing.T) {
	q := New()
	q.Push(Op{ID: "a1", Kind: "like", Entity: "a"})
	q.Push(Op{ID: "a2", Kind: "unlike", Entity: "a"})
	q.Push(Op{ID: "b1", Kind: "like", Entity: "b"})
	var mu sync.Mutex
	calls := map[string]int{}
	_ = q.Replay(func(op Op) error {
		mu.Lock()
		calls[op.ID]++
		mu.Unlock()
		if op.ID == "a1" {
			return errors.New("net down")
		}
		return nil
	})
	if calls["a1"] != 1 {
		t.Fatalf("a1 只应尝试一次（零进展即停），实为 %d", calls["a1"])
	}
	if calls["a2"] != 0 {
		t.Fatalf("a1 未成功前 a2 不应上传，实为 %d", calls["a2"])
	}
	if calls["b1"] != 1 || q.Pending("b") != 0 {
		t.Fatalf("b 不应被 a 拖住：calls=%d pending=%d", calls["b1"], q.Pending("b"))
	}
}

// 单轮上传条数受 batch 限制，避免恢复瞬间压满通道。
func TestBatchCapKeepsQueueFromFlooding(t *testing.T) {
	q := NewWithLimits(32, 3)
	for i := 0; i < 12; i++ {
		q.Push(Op{ID: fmt.Sprintf("op%d", i), Kind: "like", Entity: fmt.Sprintf("e%d", i)})
	}
	st := q.Replay(func(op Op) error { return nil })
	if st.MaxInFlight > 3 {
		t.Fatalf("单轮在途应 ≤3，实为 %d", st.MaxInFlight)
	}
	if st.Rounds < 4 {
		t.Fatalf("12 条按每轮 3 条应至少 4 轮，实为 %d", st.Rounds)
	}
}

func TestCapacityRejectsNewButKeepsOld(t *testing.T) {
	q := NewWithLimits(2, 1)
	q.Push(Op{ID: "1", Kind: "like"})
	q.Push(Op{ID: "2", Kind: "like"})
	if q.Push(Op{ID: "3", Kind: "like"}) {
		t.Fatal("满队列应拒绝新的")
	}
	if q.Rejected() != 1 {
		t.Fatalf("拒绝计数应为 1，实为 %d", q.Rejected())
	}
	if q.Pending("1") != 1 || q.Pending("2") != 1 {
		t.Fatal("已有操作不应被丢弃")
	}
}

type memStore struct{ data []byte }

func (m *memStore) Read() ([]byte, error) { return m.data, nil }
func (m *memStore) Write(b []byte) error  { m.data = append([]byte(nil), b...); return nil }

// 落盘 → 重开 → 继续传，顺序仍按 Seq，序号从断点继续。
func TestPersistAndResumeAfterReopen(t *testing.T) {
	s := &memStore{}
	q := New()
	q.Push(Op{ID: "a1", Kind: "like", Entity: "a"})
	q.Push(Op{ID: "a2", Kind: "unlike", Entity: "a"})
	q.Push(Op{ID: "b1", Kind: "like", Entity: "b"})
	if err := q.Persist(s); err != nil {
		t.Fatal(err)
	}
	q2, err := Load(s, DefaultCapacity, DefaultBatch)
	if err != nil {
		t.Fatal(err)
	}
	if q2.Len() != 3 || q2.NextSeq("a") != 2 {
		t.Fatalf("恢复后条数/序号不对：len=%d nextA=%d", q2.Len(), q2.NextSeq("a"))
	}
	if q2.Push(Op{ID: "a1", Kind: "like", Entity: "a"}) {
		t.Fatal("恢复后仍应去重")
	}
	q2.Push(Op{ID: "a3", Kind: "like", Entity: "a"})
	if q2.Pending("a") != 3 {
		t.Fatalf("恢复后应能接着分配序号，a 待传=%d", q2.Pending("a"))
	}

	// 跨实体的相对先后不承诺（它们本来就并行）；只校验每个实体内部按 Seq 递增。
	var mu sync.Mutex
	seen := map[string][]int64{}
	st := q2.Replay(func(op Op) error {
		mu.Lock()
		seen[entityOf(op)] = append(seen[entityOf(op)], op.Seq)
		mu.Unlock()
		return nil
	})
	if st.Acked != 4 || q2.Len() != 0 {
		t.Fatalf("应全部传完：acked=%d len=%d", st.Acked, q2.Len())
	}
	if got := seen["a"]; len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 3 {
		t.Fatalf("实体 a 的重放序号应严格递增 1,2,3，实为 %v", got)
	}
	if got := seen["b"]; len(got) != 1 || got[0] != 1 {
		t.Fatalf("实体 b 的重放序号应为 [1]，实为 %v", got)
	}
}

func TestRestoreRejectsBadSnapshot(t *testing.T) {
	q := New()
	if err := q.Restore([]byte(`{"ops":[{"ID":"a","Kind":"k","Entity":"e","Seq":1},{"ID":"b","Kind":"k","Entity":"e","Seq":1}]}`)); err == nil {
		t.Fatal("同一实体重复序号应被拒绝")
	}
}

// 水线以下的序号不允许再插入，避免已确认过的历史被改写。
func TestPushRejectsSeqBelowAckedWatermark(t *testing.T) {
	q := New()
	q.Push(Op{ID: "a1", Kind: "like", Entity: "a", Seq: 1})
	q.Push(Op{ID: "a2", Kind: "unlike", Entity: "a", Seq: 2})
	q.Replay(func(op Op) error { return nil })
	if q.Push(Op{ID: "late", Kind: "like", Entity: "a", Seq: 1}) {
		t.Fatal("已确认序号以下的补传应被拒绝")
	}
	if !q.Push(Op{ID: "a3", Kind: "like", Entity: "a", Seq: 3}) {
		t.Fatal("水线以上应接受")
	}
}
