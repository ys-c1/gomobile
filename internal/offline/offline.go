// Package offline 做离线操作队列、去重与冲突合并。
package offline

import "gomobile/internal/model"

// Op 是一条离线操作。
type Op struct {
	ID      string
	Kind    string
	Payload string
	At      int
}

// Queue 是离线队列。
type Queue struct {
	ops  []Op
	seen map[string]bool
}

// New 建队列。
func New() *Queue { return &Queue{seen: map[string]bool{}} }

// Push 入队，重复 ID 返回 false。
func (q *Queue) Push(op Op) bool {
	if op.ID == "" || q.seen[op.ID] {
		return false
	}
	q.seen[op.ID] = true
	q.ops = append(q.ops, op)
	return true
}

// Drain 取出前 n 条并出队。
func (q *Queue) Drain(n int) []Op {
	if n <= 0 || len(q.ops) == 0 {
		return nil
	}
	if n > len(q.ops) {
		n = len(q.ops)
	}
	out := append([]Op(nil), q.ops[:n]...)
	q.ops = q.ops[n:]
	return out
}

// Len 返回队列长度。
func (q *Queue) Len() int { return len(q.ops) }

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
