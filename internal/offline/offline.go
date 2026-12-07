// Package offline 做离线操作队列。
//
// 队列的几条硬约束：
//   - 同一实体的操作在本地分配严格递增的序号 Seq；
//   - 上传/重放严格按 Seq，不按入队顺序、时间戳或回包先后；
//   - 同一实体同一时刻最多一条操作在途，跨实体可以并行；
//   - 队列长度有上限，单轮上传条数也有上限，避免恢复时压满通道；
//   - 队列可快照到本地存储，重开后从快照继续。
package offline

import (
	"encoding/json"
	"fmt"
	"sync"

	"gomobile/internal/model"
)

// 默认上限：队列总长度与每轮并行上传条数。
const (
	DefaultCapacity = 256
	DefaultBatch    = 8
)

// Op 是一条离线操作。
//
// Entity 标识操作作用的对象；为空时退化为以 ID 作为独立实体（旧数据兼容）。
// Seq 是同一实体内的本地序号，由队列分配；Push 时若为 0 则自动顺延。
type Op struct {
	ID      string
	Kind    string
	Payload string
	Entity  string
	Seq     int64
	At      int
}

// Queue 是离线队列。
type Queue struct {
	mu       sync.Mutex
	ops      []Op
	seen     map[string]bool // ID 去重
	usedSeq  map[string]bool // 实体 + Seq 去重
	next     map[string]int64
	acked    map[string]int64 // 每个实体已确认的最大 Seq，水线以下的序号不可再插队
	capacity int
	batch    int
	rejected int // 因队列满被拒的条数
}

// New 用默认上限建队列。
func New() *Queue { return NewWithLimits(DefaultCapacity, DefaultBatch) }

// NewWithLimits 指定队列长度上限与单轮上传上限。
func NewWithLimits(capacity, batch int) *Queue {
	if capacity <= 0 {
		capacity = DefaultCapacity
	}
	if batch <= 0 {
		batch = DefaultBatch
	}
	if batch > capacity {
		batch = capacity
	}
	return &Queue{
		seen:     map[string]bool{},
		usedSeq:  map[string]bool{},
		next:     map[string]int64{},
		acked:    map[string]int64{},
		capacity: capacity,
		batch:    batch,
	}
}

func entityOf(op Op) string {
	if op.Entity != "" {
		return op.Entity
	}
	return op.ID
}

func seqKey(entity string, seq int64) string {
	return fmt.Sprintf("%s\x00%d", entity, seq)
}

// Push 入队。重复 ID、非法字段、非递增序号、队列已满都返回 false。
//
// 队列满时拒绝新操作而不是丢弃旧操作：已经被用户确认过的操作不能悄悄消失，
// 否则服务端终态会缺一段历史。
func (q *Queue) Push(op Op) bool {
	if op.ID == "" || op.Kind == "" {
		return false
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.seen[op.ID] {
		return false
	}
	if len(q.ops) >= q.capacity {
		q.rejected++
		return false
	}
	e := entityOf(op)
	if op.Seq <= 0 {
		q.next[e]++
		op.Seq = q.next[e]
	} else {
		// 显式序号来自设备本地记录：它可以与入队顺序不一致（P1 连点两次而 P2
		// 先落盘），但必须大于该实体已确认的水线、且未被占用。
		if op.Seq <= q.acked[e] {
			return false
		}
		if op.Seq > q.next[e] {
			q.next[e] = op.Seq
		}
	}
	key := seqKey(e, op.Seq)
	if q.usedSeq[key] {
		return false
	}
	q.seen[op.ID] = true
	q.usedSeq[key] = true
	q.ops = append(q.ops, op)
	return true
}

// Rejected 返回因队列满被拒绝的累计条数。
func (q *Queue) Rejected() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.rejected
}

// Len 返回队列长度。
func (q *Queue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.ops)
}

// Pending 返回某实体尚未确认的条数。
func (q *Queue) Pending(entity string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := 0
	for _, op := range q.ops {
		if entityOf(op) == entity {
			n++
		}
	}
	return n
}

// NextSeq 返回某实体下一条将被分配的本地序号（只读，便于测试和日志）。
func (q *Queue) NextSeq(entity string) int64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.next[entity]
}

// readyLocked 选出可并行上传的一批操作：每个实体只取 Seq 最小的一条，
// 条数不超过 batch。blocked 中的实体被跳过。返回的是副本，操作仍留在队列里，
// 等确认后才删除。
func (q *Queue) readyLocked(n int, blocked map[string]bool) []Op {
	if n <= 0 || len(q.ops) == 0 {
		return nil
	}
	if n > q.capacity {
		n = q.capacity
	}
	head := make(map[string]int, len(q.ops))
	for i, op := range q.ops {
		e := entityOf(op)
		if blocked[e] {
			continue
		}
		if h, ok := head[e]; !ok || q.ops[h].Seq > op.Seq {
			head[e] = i
		}
	}
	out := make([]Op, 0, n)
	taken := make(map[string]bool, n)
	for i, op := range q.ops {
		e := entityOf(op)
		if h, ok := head[e]; !ok || h != i || taken[e] {
			continue
		}
		taken[e] = true
		out = append(out, op)
		if len(out) == n {
			break
		}
	}
	return out
}

// Ready 返回当前可并行上传的一批（同实体至多一条），不删除。
func (q *Queue) Ready(n int) []Op {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.readyLocked(n, nil)
}

// Ack 确认一条操作成功上传，从队列移除。
func (q *Queue) Ack(id string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.removeLocked(id)
}

func (q *Queue) removeLocked(id string) bool {
	for i, op := range q.ops {
		if op.ID == id {
			e := entityOf(op)
			if op.Seq > q.acked[e] {
				q.acked[e] = op.Seq
			}
			delete(q.usedSeq, seqKey(e, op.Seq))
			delete(q.seen, op.ID)
			q.ops = append(q.ops[:i], q.ops[i+1:]...)
			return true
		}
	}
	return false
}

// Drain 取出一批并立即出队，供旧调用方使用。
//
// 注意：Drain 在调用方拿到操作时就删除了它，上传失败无法放回；需要可靠重放请用
// Replay/Ack。Drain 同样保证同一实体至多取一条，且按 Seq 的先后取。
func (q *Queue) Drain(n int) []Op {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := q.readyLocked(n, nil)
	for _, op := range out {
		q.removeLocked(op.ID)
	}
	return out
}

// Transport 上传一条操作，返回 nil 表示服务端确认。
type Transport func(Op) error

// Stats 是一次 Replay 的统计。
type Stats struct {
	Rounds      int // 轮数
	Acked       int // 成功确认条数
	Failed      int // 失败尝试次数（失败的操作留在原实体队首等待重试）
	MaxInFlight int // 单轮最大并行条数
}

// Replay 反复执行直到没有可执行操作，或某一轮零进展（如持续断网）。
//
// 每一轮：每个实体取 Seq 最小的一条，最多 batch 条，跨实体并行上传；同一实体在
// 上一轮确认成功之前不会进入下一轮。失败的操作留在队首，阻塞本实体后续操作，
// 但不会阻塞其他实体。失败的实体本轮不再重试，等下一次 Replay 或网络回调。
func (q *Queue) Replay(t Transport) Stats {
	var st Stats
	if t == nil {
		return st
	}
	blocked := map[string]bool{}
	for {
		batch := q.ready(q.batchSize(), blocked)
		if len(batch) == 0 {
			return st
		}
		st.Rounds++
		if len(batch) > st.MaxInFlight {
			st.MaxInFlight = len(batch)
		}
		errs := make([]error, len(batch))
		var wg sync.WaitGroup
		for i := range batch {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				errs[i] = t(batch[i])
			}(i)
		}
		wg.Wait()
		for i, op := range batch {
			if errs[i] == nil {
				if q.Ack(op.ID) {
					st.Acked++
				}
			} else {
				st.Failed++
				blocked[entityOf(op)] = true
			}
		}
	}
}

func (q *Queue) ready(n int, blocked map[string]bool) []Op {
	q.mu.Lock()
	defer q.mu.Unlock()
	if blocked == nil {
		blocked = map[string]bool{}
	}
	return q.readyLocked(n, blocked)
}

func (q *Queue) batchSize() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.batch
}

// Merge 合并同 ID 的两条操作；载荷不同视为冲突，保留时间较晚的一条。
func Merge(a, b Op) (Op, bool) {
	if a.ID != b.ID {
		return Op{}, false
	}
	if a.Payload == b.Payload {
		return a, false
	}
	if b.At > a.At {
		return b, true
	}
	return a, true
}

// snapshot 是本地存储格式。
type snapshot struct {
	Ops      []Op             `json:"ops"`
	Next     map[string]int64 `json:"next"`
	Acked    map[string]int64 `json:"acked"`
	Rejected int              `json:"rejected"`
}

// Snapshot 序列化队列，用于落本地存储。
func (q *Queue) Snapshot() ([]byte, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	s := snapshot{Ops: append([]Op(nil), q.ops...), Next: map[string]int64{},
		Acked: map[string]int64{}, Rejected: q.rejected}
	for k, v := range q.next {
		s.Next[k] = v
	}
	for k, v := range q.acked {
		s.Acked[k] = v
	}
	return json.Marshal(s)
}

// Restore 用快照替换当前队列内容，保留队列长度与批次上限。
//
// 恢复后 next/seen 都会重建，下一次 Push 会从各实体原有序号之后继续。
func (q *Queue) Restore(data []byte) error {
	var s snapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return fmt.Errorf("%w: 离线队列快照损坏: %v", model.ErrBadOption, err)
	}
	if s.Ops == nil {
		s.Ops = []Op{}
	}
	if len(s.Ops) > q.capacity {
		return fmt.Errorf("%w: 快照 %d 条超过上限 %d", model.ErrBadOption, len(s.Ops), q.capacity)
	}
	seen := make(map[string]bool, len(s.Ops))
	used := make(map[string]bool, len(s.Ops))
	next := make(map[string]int64, len(s.Next))
	acked := make(map[string]int64, len(s.Acked))
	for k, v := range s.Acked {
		acked[k] = v
	}
	for _, op := range s.Ops {
		if op.ID == "" || op.Kind == "" || op.Seq <= 0 {
			return fmt.Errorf("%w: 快照含非法操作 %q", model.ErrBadOption, op.ID)
		}
		e := entityOf(op)
		if seen[op.ID] {
			return fmt.Errorf("%w: 快照含重复 ID %q", model.ErrBadOption, op.ID)
		}
		k := seqKey(e, op.Seq)
		if used[k] {
			return fmt.Errorf("%w: 快照含重复序号 %s#%d", model.ErrBadOption, e, op.Seq)
		}
		seen[op.ID] = true
		used[k] = true
		if op.Seq > next[e] {
			next[e] = op.Seq
		}
	}
	for e, v := range s.Next {
		if v > next[e] {
			next[e] = v
		}
	}
	q.ops = append([]Op(nil), s.Ops...)
	q.seen = seen
	q.usedSeq = used
	q.next = next
	q.acked = acked
	q.rejected = s.Rejected
	return nil
}

// Store 是本地存储的最小接口，页面重开时从这里读回快照。
type Store interface {
	Read() ([]byte, error)
	Write([]byte) error
}

// Persist 把队列写入本地存储。
func (q *Queue) Persist(s Store) error {
	data, err := q.Snapshot()
	if err != nil {
		return err
	}
	return s.Write(data)
}

// Load 从本地存储恢复队列；存储为空视为新的空队列。
func Load(s Store, capacity, batch int) (*Queue, error) {
	q := NewWithLimits(capacity, batch)
	data, err := s.Read()
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return q, nil
	}
	if err := q.Restore(data); err != nil {
		return nil, err
	}
	return q, nil
}
