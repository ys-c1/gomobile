// Package offline 的冲突模型。
//
// 两台设备对同一字段改成不同值即为真冲突。引擎不会静默吞掉，
// 而是生成一条 Conflict 挂到待办里，由 UI 弹给用户选择一次；
// 选择结果以 P0 优先级落盘，并回写审计日志。
package offline

import (
	"fmt"
	"sort"
	"sync"

	"gomobile/internal/model"
)

// Conflict 是一个待用户裁决的字段级冲突。
type Conflict struct {
	ID       string   `json:"id"` // 全局唯一，形如 memoID#field
	MemoID   string   `json:"memo_id"`
	Field    string   `json:"field"`
	Base     FieldVer `json:"base"`    // 共同基线值
	A        FieldVer `json:"a"`       // 设备 A 的版本
	B        FieldVer `json:"b"`       // 设备 B 的版本
	Pending  FieldVer `json:"pending"` // P3 时间兜底的临时落盘版本
	Resolved bool     `json:"resolved"`
	Chosen   string   `json:"chosen"`    // 裁决后选中的值
	ChosenBy string   `json:"chosen_by"` // 裁决来源（用户选择时固定 SrcUser）
	AtMS     int64    `json:"at_ms"`     // 冲突产生时间
}

// SrcUser 标记用户手动裁决，区别于任何设备。
const SrcUser = "user"

// ConflictID 生成冲突主键：同一备忘同一字段只有一条未决冲突。
func ConflictID(memoID, field string) string { return memoID + "#" + field }

// Options 是一次合并的入参。
type Options struct {
	MemoID   string
	Base     Snapshot // 两台设备分叉前的共同基线
	A        Snapshot // 设备 A 上的当前版本
	B        Snapshot // 设备 B 上的当前版本
	SrcAName string   // 缺省 SrcA
	SrcBName string   // 缺省 SrcB
	// FieldAtA / FieldAtB 按字段覆盖版本时间（毫秒），用于同整包时间戳下保留字段级先后。
	FieldAtA map[string]int64
	FieldAtB map[string]int64
}

// MergeResult 是一次字段级合并的产出。
type MergeResult struct {
	Merged    Snapshot    // 合并后的字段版本表（P3 冲突字段为临时值，待裁决）
	Conflicts []*Conflict // 本次新产生或仍挂起的真冲突
	Entries   []JournalEntry
}

// Engine 持有审计簿与冲突表，所有方法并发安全。
type Engine struct {
	journal *Journal

	mu        sync.Mutex
	conflicts map[string]*Conflict // ConflictID -> 冲突
}

// NewEngine 建合并引擎。
func NewEngine(j *Journal) *Engine {
	if j == nil {
		j = NewJournal()
	}
	return &Engine{journal: j, conflicts: map[string]*Conflict{}}
}

// Journal 暴露审计簿供回看。
func (e *Engine) Journal() *Journal { return e.journal }

// PendingConflicts 返回全部未裁决冲突，ID 升序，UI 直接拿来弹提示。
func (e *Engine) PendingConflicts() []*Conflict {
	e.mu.Lock()
	defer e.mu.Unlock()
	var ids []string
	for id, c := range e.conflicts {
		if !c.Resolved {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	out := make([]*Conflict, 0, len(ids))
	for _, id := range ids {
		out = append(out, e.conflicts[id])
	}
	return out
}

// Conflict 按主键取冲突。
func (e *Engine) Conflict(id string) (*Conflict, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c, ok := e.conflicts[id]
	return c, ok
}

// Merge 按字段粒度合并两份分叉版本。
//
// 对每个字段依优先级 P1→P2→P3→P4 裁决（P0 留给 Solve）：
//   - 仅一台改过：P1 单边采用；
//   - 两台同向改值：P2 等价合并；
//   - 两台异向改值：P3 时间兜底 + 登记待裁决冲突；
//   - 都没改：P4 沿用基线。
func (e *Engine) Merge(opt Options) (MergeResult, error) {
	if opt.MemoID == "" {
		return MergeResult{}, fmt.Errorf("%w: MemoID 为空", model.ErrBadOption)
	}
	if opt.SrcAName == "" {
		opt.SrcAName = SrcA
	}
	if opt.SrcBName == "" {
		opt.SrcBName = SrcB
	}
	res := MergeResult{Merged: make(Snapshot, FieldCount)}

	for _, f := range Fields {
		base := opt.Base[f]
		va, aChanged := pickVer(opt.A, f, base)
		vb, bChanged := pickVer(opt.B, f, base)
		va.Src = opt.SrcAName // 允许调用方用真实设备 ID 覆盖缺省来源名
		vb.Src = opt.SrcBName
		if at, ok := opt.FieldAtA[f]; ok {
			va.AtMS = at
		}
		if at, ok := opt.FieldAtB[f]; ok {
			vb.AtMS = at
		}

		switch {
		case !aChanged && !bChanged:
			// P4：双方都没动。
			res.Merged[f] = base
			res.Entries = append(res.Entries, e.journal.append(JournalEntry{
				MemoID: opt.MemoID, Field: f, Priority: P4Base, Reason: reasonOf(P4Base),
				WinnerSrc: SrcBase, WinnerVal: base.Value, AtMS: nowMS(),
			}))

		case aChanged && !bChanged:
			// P1：只 A 改过，B 没动过该字段、没有参与竞争，故不记负方，只留 A 的来源。
			res.Merged[f] = va
			res.Entries = append(res.Entries, e.journal.append(JournalEntry{
				MemoID: opt.MemoID, Field: f, Priority: P1SingleSide, Reason: reasonOf(P1SingleSide),
				WinnerSrc: va.Src, WinnerVal: va.Value, AtMS: nowMS(),
			}))

		case !aChanged && bChanged:
			// P1：只 B 改过，同理不记负方。
			res.Merged[f] = vb
			res.Entries = append(res.Entries, e.journal.append(JournalEntry{
				MemoID: opt.MemoID, Field: f, Priority: P1SingleSide, Reason: reasonOf(P1SingleSide),
				WinnerSrc: vb.Src, WinnerVal: vb.Value, AtMS: nowMS(),
			}))

		case va.Value == vb.Value:
			// P2：两边改成一样，署名合并为双设备。
			merged := FieldVer{Value: va.Value, Src: va.Src + "+" + vb.Src, AtMS: max64(va.AtMS, vb.AtMS)}
			res.Merged[f] = merged
			res.Entries = append(res.Entries, e.journal.append(JournalEntry{
				MemoID: opt.MemoID, Field: f, Priority: P2SameChange, Reason: reasonOf(P2SameChange),
				WinnerSrc: merged.Src, WinnerVal: merged.Value, AtMS: nowMS(),
			}))

		default:
			// P3：真冲突。取字段级较晚者做临时落盘，同时登记冲突等用户裁决。
			pending := va
			if vb.AtMS > va.AtMS {
				pending = vb
			}
			res.Merged[f] = pending
			c := e.upsertConflict(opt.MemoID, f, base, va, vb, pending)
			res.Conflicts = append(res.Conflicts, c)
			res.Entries = append(res.Entries, e.journal.append(JournalEntry{
				MemoID: opt.MemoID, Field: f, Priority: P3LatestWins, Reason: reasonOf(P3LatestWins),
				WinnerSrc: pending.Src, WinnerVal: pending.Value,
				LoserSrc: loserOf(pending.Src, va, vb), LoserVal: loserValOf(pending.Src, va, vb),
				ConflictID: c.ID, AtMS: nowMS(),
			}))
		}
	}
	return res, nil
}

// Solve 由用户在冲突提示页选择一次。pick 取 SrcA/SrcB，也允许给自定义值。
// 裁决以 P0 落盘，冲突关闭，审计补一条用户裁决记录。
func (e *Engine) Solve(conflictID string, pick string, customValue string) (Snapshot, error) {
	e.mu.Lock()
	c, ok := e.conflicts[conflictID]
	if !ok {
		e.mu.Unlock()
		return nil, fmt.Errorf("%w: 冲突 %q 不存在", model.ErrBadOption, conflictID)
	}
	if c.Resolved {
		e.mu.Unlock()
		return nil, fmt.Errorf("%w: 冲突 %q 已裁决", model.ErrBadOption, conflictID)
	}

	chosen, src, err := c.choice(pick, customValue)
	if err != nil {
		e.mu.Unlock()
		return nil, err
	}
	c.Resolved = true
	c.Chosen = chosen
	c.ChosenBy = SrcUser
	c.Pending = FieldVer{Value: chosen, Src: src, AtMS: nowMS()}
	res := Snapshot{c.Field: c.Pending}

	e.mu.Unlock()
	e.journal.append(JournalEntry{
		MemoID: c.MemoID, Field: c.Field, Priority: P0UserChoice, Reason: ReasonUserChoice,
		WinnerSrc: src, WinnerVal: chosen,
		LoserSrc: loserOf(src, c.A, c.B), LoserVal: loserValOf(src, c.A, c.B),
		ConflictID: c.ID, AtMS: nowMS(),
	})
	return res, nil
}

// choice 解析用户选择：选 A、选 B 或填自定义值。
func (c *Conflict) choice(pick, customValue string) (string, string, error) {
	switch pick {
	case SrcA:
		return c.A.Value, c.A.Src, nil
	case SrcB:
		return c.B.Value, c.B.Src, nil
	case SrcUser:
		if customValue == "" {
			return "", "", fmt.Errorf("%w: 自定义值不能为空", model.ErrBadOption)
		}
		return customValue, SrcUser, nil
	}
	return "", "", fmt.Errorf("%w: 未知选择 %q", model.ErrBadOption, pick)
}

// upsertConflict 登记冲突；同字段重复合并时复用未决记录，刷新两边版本。
func (e *Engine) upsertConflict(memoID, field string, base, va, vb, pending FieldVer) *Conflict {
	id := ConflictID(memoID, field)
	if c, ok := e.conflicts[id]; ok && !c.Resolved {
		c.A, c.B, c.Base, c.Pending = va, vb, base, pending
		return c
	}
	c := &Conflict{
		ID: id, MemoID: memoID, Field: field, Base: base,
		A: va, B: vb, Pending: pending, AtMS: nowMS(),
	}
	e.conflicts[id] = c
	return c
}

// pickVer 取一侧快照中某字段的版本，并判断它相对基线是否被改过。
func pickVer(snap Snapshot, field string, base FieldVer) (FieldVer, bool) {
	v, ok := snap[field]
	if !ok {
		return base, false
	}
	return v, v.Value != base.Value
}

func loserOf(winnerSrc string, va, vb FieldVer) string {
	if winnerSrc == va.Src {
		return vb.Src
	}
	if winnerSrc == vb.Src {
		return va.Src
	}
	return SrcUser
}

func loserValOf(winnerSrc string, va, vb FieldVer) string {
	if winnerSrc == va.Src {
		return vb.Value
	}
	if winnerSrc == vb.Src {
		return va.Value
	}
	return ""
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
