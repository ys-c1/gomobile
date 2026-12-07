// Package offline 做离线操作队列、去重与冲突合并。
//
// 本文件定义备忘（Memo）的字段模型：每个字段独立携带值、来源设备与修改时间，
// 合并以字段为最小粒度，不再整条替换。
package offline

import (
	"fmt"

	"gomobile/internal/model"
)

// 备忘的字段名，固定顺序即 UI 与审计里的展示顺序。
const (
	FieldTitle    = "title"
	FieldContent  = "content"
	FieldTags     = "tags"
	FieldColor    = "color"
	FieldPinned   = "pinned"
	FieldRemindAt = "remind_at"
)

// Fields 是备忘参与合并的全部字段，顺序固定。
var Fields = []string{
	FieldTitle, FieldContent, FieldTags,
	FieldColor, FieldPinned, FieldRemindAt,
}

// FieldCount 是字段数，供外部做容量预估与断言。
const FieldCount = 6

// 来源设备标记。空串表示基线（未被任何设备改过）。
const (
	SrcBase = ""
	SrcA    = "device-A"
	SrcB    = "device-B"
)

// Memo 是一条备忘。字段全部为字符串，便于 gomobile 绑定与 JSON 落盘；
// 布尔/时间类字段由上层自行约定编码（如 pinned 用 "1"/"0"）。
type Memo struct {
	ID       string
	Title    string
	Content  string
	Tags     string
	Color    string
	Pinned   string
	RemindAt string
}

// Field 取某个字段的值，未知字段返回错误。
func (m Memo) Field(name string) (string, error) {
	switch name {
	case FieldTitle:
		return m.Title, nil
	case FieldContent:
		return m.Content, nil
	case FieldTags:
		return m.Tags, nil
	case FieldColor:
		return m.Color, nil
	case FieldPinned:
		return m.Pinned, nil
	case FieldRemindAt:
		return m.RemindAt, nil
	}
	return "", fmt.Errorf("%w: 未知字段 %q", model.ErrBadOption, name)
}

// WithField 返回改好单个字段的副本，未知字段返回错误。
// 合并引擎只在内部构造结果时调用，入参备忘不会被原地修改。
func (m Memo) WithField(name, value string) (Memo, error) {
	switch name {
	case FieldTitle:
		m.Title = value
	case FieldContent:
		m.Content = value
	case FieldTags:
		m.Tags = value
	case FieldColor:
		m.Color = value
	case FieldPinned:
		m.Pinned = value
	case FieldRemindAt:
		m.RemindAt = value
	default:
		return m, fmt.Errorf("%w: 未知字段 %q", model.ErrBadOption, name)
	}
	return m, nil
}

// Snapshot 是一条备忘按字段拆开的版本表：字段 -> 该字段的版本（值/来源/时间）。
type Snapshot map[string]FieldVer

// FieldVer 是单个字段在某台设备上的版本。
type FieldVer struct {
	Value string `json:"value"` // 字段值
	Src   string `json:"src"`   // 最后修改该字段的设备，SrcBase 表示沿用基线
	AtMS  int64  `json:"at_ms"` // 最后修改时间（毫秒）
}

// SnapshotOf 把备忘拍平成字段版本表。src 为来源设备，atMS 为整表修改时间。
func SnapshotOf(m Memo, src string, atMS int64) Snapshot {
	snap := make(Snapshot, FieldCount)
	for _, f := range Fields {
		v, _ := m.Field(f)
		snap[f] = FieldVer{Value: v, Src: src, AtMS: atMS}
	}
	return snap
}

// MemoOf 把字段版本表还原成备忘。
func MemoOf(id string, snap Snapshot) Memo {
	m := Memo{ID: id}
	for _, f := range Fields {
		if ver, ok := snap[f]; ok {
			m, _ = m.WithField(f, ver.Value)
		}
	}
	return m
}

// Diff 比较某台设备的快照与共同基线，返回该设备真正改过的字段集合。
func Diff(base, side Snapshot) map[string]bool {
	changed := make(map[string]bool)
	for _, f := range Fields {
		b, bok := base[f]
		s, sok := side[f]
		if bok != sok || b.Value != s.Value {
			changed[f] = true
		}
	}
	return changed
}
