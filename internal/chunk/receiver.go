package chunk

import (
	"sort"
	"sync"
)

// Receiver 是接收端的拼包器：按 Seq 收集分片，容忍乱序与重复，
// 维护缺失集合供 Nak；全部到齐后按序拼接并可逐片取出。
//
// 一个 Receiver 对应一个 TID。它不做网络重传，只提供“拼不齐时缺哪些片”的事实。
type Receiver struct {
	tid   string
	total int

	mu     sync.Mutex
	chunks map[int][]byte
}

// NewReceiver 建拼包器。total 来自数据帧声明的分片总数。
func NewReceiver(tid string, total int) *Receiver {
	return &Receiver{tid: tid, total: total, chunks: make(map[int][]byte, total)}
}

// TID 返回传输 ID。
func (r *Receiver) TID() string { return r.tid }

// Total 返回声明的分片总数。
func (r *Receiver) Total() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.total
}

// Handle 接收一帧已通过 CRC 校验的数据帧。重复 Seq 幂等（保留首次）。
func (r *Receiver) Handle(f *Frame, raw []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if f.Total > 0 {
		r.total = f.Total
	}
	if _, ok := r.chunks[f.Seq]; ok {
		return
	}
	cp := make([]byte, len(raw))
	copy(cp, raw)
	r.chunks[f.Seq] = cp
}

// Has 报告某片是否已收到。
func (r *Receiver) Has(seq int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.chunks[seq]
	return ok
}

// Received 返回已收片数。
func (r *Receiver) Received() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.chunks)
}

// Missing 返回缺失序号的升序列表（0..total-1 中未收到的）。
func (r *Receiver) Missing() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	missing := make([]int, 0, r.total-len(r.chunks))
	for i := 0; i < r.total; i++ {
		if _, ok := r.chunks[i]; !ok {
			missing = append(missing, i)
		}
	}
	return missing
}

// Complete 报告是否已收齐 total 片。
func (r *Receiver) Complete() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.chunks) == r.total
}

// Chunk 取某片原始字节（不存在返回 nil）。
func (r *Receiver) Chunk(seq int) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.chunks[seq]
}

// Ordered 返回按序号排好的全部片字节（每片一份拷贝）。
func (r *Receiver) Ordered() [][]byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([][]byte, 0, len(r.chunks))
	for i := 0; i < r.total; i++ {
		if b, ok := r.chunks[i]; ok {
			cp := make([]byte, len(b))
			copy(cp, b)
			out = append(out, cp)
		}
	}
	return out
}

// Assemble 按序拼接所有分片为完整负载（字节流模式）。
// 未齐时返回 ErrRetransmitExhausted 风格的缺失错误由调用方先走 Nak。
func (r *Receiver) Assemble() ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.chunks) != r.total {
		return nil, &IncompleteError{Missing: r.missingLocked()}
	}
	n := 0
	for i := 0; i < r.total; i++ {
		n += len(r.chunks[i])
	}
	out := make([]byte, 0, n)
	for i := 0; i < r.total; i++ {
		out = append(out, r.chunks[i]...)
	}
	return out, nil
}

func (r *Receiver) missingLocked() []int {
	missing := make([]int, 0, r.total-len(r.chunks))
	for i := 0; i < r.total; i++ {
		if _, ok := r.chunks[i]; !ok {
			missing = append(missing, i)
		}
	}
	sort.Ints(missing)
	return missing
}

// IncompleteError 表示拼包尚未齐，携带缺失序号。
type IncompleteError struct {
	Missing []int
}

func (e *IncompleteError) Error() string {
	return "chunk: 分片未齐，缺片=" + joinInts(e.Missing)
}

func joinInts(xs []int) string {
	if len(xs) == 0 {
		return "[]"
	}
	b := make([]byte, 0, len(xs)*4)
	for i, x := range xs {
		if i > 0 {
			b = append(b, ',')
		}
		if x == 0 {
			b = append(b, '0')
			continue
		}
		var buf [12]byte
		pos := len(buf)
		for x > 0 {
			pos--
			buf[pos] = byte('0' + x%10)
			x /= 10
		}
		b = append(b, buf[pos:]...)
	}
	return string(b)
}
