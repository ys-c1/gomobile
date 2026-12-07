// Package fold 做同键通知的时间窗折叠。
//
// 折叠只决定“展示成几条”；未读数单独由 TotalUnread 维护，
// 每条入列通知都使未读 +1，绝不允许用折叠后的条数反推未读数。
package fold

import (
	"sort"
	"sync"
	"time"

	"gomobile/internal/model"
)

// Item 是一条待折叠通知。Key 相同才可能折进同组。
type Item struct {
	Key   string
	Title string
	At    time.Time
}

// Group 是折叠后的一组通知。
type Group struct {
	Key     string
	Count   int // 该组累计并入的原始通知条数
	Unread  int // 该组未读条数；已读整组清零
	FirstAt time.Time
	LastAt  time.Time
}

// Folder 按 Key 维护折叠组；同一 Key 在窗口外可产生多个组。零值不可用，须用 New 构造。
type Folder struct {
	mu     sync.Mutex
	window time.Duration
	groups map[string][]*Group // 每 Key 的组序列，新组追加在末尾
	order  []*Group            // 全部组按创建顺序排列，Rows 直接取其长度
}

// New 建折叠器。window 是折叠阈值：同键相邻两条间隔 <= window 即并入同一组。
func New(window time.Duration) (*Folder, error) {
	if window <= 0 {
		return nil, model.ErrBadOption
	}
	return &Folder{window: window, groups: map[string][]*Group{}}, nil
}

// Push 入列一条通知，返回它所属折叠组当前的累计条数。
// 调用方须按到达时间有序入列；乱序入列不保证分组正确。
func (f *Folder) Push(it Item) (int, error) {
	if it.Key == "" || it.At.IsZero() {
		return 0, model.ErrBadOption
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	gs := f.groups[it.Key]
	if n := len(gs); n > 0 && it.At.Sub(gs[n-1].LastAt) <= f.window {
		g := gs[n-1]
		g.Count++
		g.Unread++
		g.LastAt = it.At
		return g.Count, nil
	}
	// 没有在折叠窗内的旧组：另起一组，旧组保留。
	g := &Group{Key: it.Key, Count: 1, Unread: 1, FirstAt: it.At, LastAt: it.At}
	f.groups[it.Key] = append(gs, g)
	f.order = append(f.order, g)
	return 1, nil
}

// Groups 返回各折叠组的快照，按 Key、再按首条时间排序，保证输出确定。
func (f *Folder) Groups() []Group {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Group, 0, len(f.order))
	for _, g := range f.order {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Key != out[j].Key {
			return out[i].Key < out[j].Key
		}
		return out[i].FirstAt.Before(out[j].FirstAt)
	})
	return out
}

// Rows 是折叠后实际展示的条数（组数），只反映视觉合并，不含未读语义。
func (f *Folder) Rows() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.order)
}

// TotalUnread 是独立维护的未读计数字段：等于各组 Unread 之和，
// 与 Rows 无关，五条折成一条时这里仍是 5。
func (f *Folder) TotalUnread() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, g := range f.order {
		n += g.Unread
	}
	return n
}

// MarkAllRead 整组标记已读：未读清零，折叠组保留以便继续并入新通知。
func (f *Folder) MarkAllRead() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, g := range f.order {
		g.Unread = 0
	}
}
