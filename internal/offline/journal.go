// Package offline 的合并审计日志。
//
// 每个字段的每次落盘都留一条 JournalEntry，回答三个问题：
// 谁（来源设备）、在什么时候、按什么规则覆盖了谁的什么值。
// 用户可在"合并记录"页按备忘/时间回看。
package offline

import (
	"sort"
	"sync"
	"time"
)

// JournalEntry 是一条字段级合并记录。
type JournalEntry struct {
	Seq         int64    `json:"seq"`          // 单调递增序号，也是展示顺序
	MemoID      string   `json:"memo_id"`      // 哪条备忘
	Field       string   `json:"field"`        // 哪个字段
	Priority    Priority `json:"priority"`     // 优先级档位数值（0-4）
	PriorityTag string   `json:"priority_tag"` // 可读档位名，如 P1-单边修改
	Reason      string   `json:"reason"`       // 机器可读原因码，见 Reason* 常量
	WinnerSrc   string   `json:"winner_src"`   // 最终落盘值的来源设备
	WinnerVal   string   `json:"winner_val"`
	LoserSrc    string   `json:"loser_src"` // 被覆盖值的来源设备；无对立方时为空
	LoserVal    string   `json:"loser_val"`
	ConflictID  string   `json:"conflict_id"` // 若产生过待裁决冲突，关联其 ID，否则为空
	AtMS        int64    `json:"at_ms"`       // 记录写入时间（墙钟毫秒）
}

// Journal 是线程安全的合并记录簿，进程内可用，落盘由上层序列化 Entries。
type Journal struct {
	mu      sync.Mutex
	seq     int64
	entries []JournalEntry
}

// NewJournal 建空记录簿。
func NewJournal() *Journal { return &Journal{} }

// append 落一条记录并返回带序号的副本。
func (j *Journal) append(e JournalEntry) JournalEntry {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.seq++
	e.Seq = j.seq
	e.PriorityTag = e.Priority.String()
	j.entries = append(j.entries, e)
	return e
}

// Entries 返回按时间顺序的全量副本。
func (j *Journal) Entries() []JournalEntry {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]JournalEntry(nil), j.entries...)
}

// ByMemo 回看单条备忘的全部字段合并记录，按序号升序。
func (j *Journal) ByMemo(memoID string) []JournalEntry {
	var out []JournalEntry
	j.mu.Lock()
	for _, e := range j.entries {
		if e.MemoID == memoID {
			out = append(out, e)
		}
	}
	j.mu.Unlock()
	sort.SliceStable(out, func(i, k int) bool { return out[i].Seq < out[k].Seq })
	return out
}

// Len 返回记录条数。
func (j *Journal) Len() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return len(j.entries)
}

// nowMS 是可注入的时钟，测试里固定时间，默认取墙钟。
var nowMS = func() int64 { return time.Now().UnixMilli() }
