// Package scene 记录并还原页面现场。
//
// 事故背景：进程被系统回收后回到前台，宿主只重进了首页，导航栈、滚动位置
// 与表单草稿全部丢失，于是出现白屏或“回到了错误的一页”。本包把“现场”定义
// 为一份可持久化的快照：
//
//   - 导航栈：每一层的页面类型、路由与关键参数（页面实例身份）；
//   - 栈顶位置：恢复后应显示哪一层；
//   - 滚动位置：每个页面按区域记录偏移，只还原栈会让列表跳回顶部；
//   - 关键表单：编辑中的草稿等无法从服务端重新取回的输入。
//
// 现场按 JSON 持久化，带版本号；还原由 Registry 按页面类型分派、逐层重建。
package scene

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
)

// Version 是现场快照的架构版本。读取时不接受其他版本，避免用错误的字段
// 布局解释旧数据而还原出半截页面。
const Version = 1

var (
	// ErrBadScene 表示现场结构损坏：栈顶越界、滚动偏移为负等。
	ErrBadScene = errors.New("现场非法")
	// ErrEmptyScene 表示现场没有页面栈，无法还原。
	ErrEmptyScene = errors.New("现场为空")
	// ErrVersion 表示现场版本与当前实现不兼容。
	ErrVersion = errors.New("现场版本不支持")
)

// Field 是现场中的一个持久化字段。
type Field string

const (
	// FieldStack 是导航栈本身（层数与栈顶位置）。
	FieldStack Field = "stack"
	// FieldRoute 是每一层的路由。
	FieldRoute Field = "route"
	// FieldType 是每一层的页面类型，决定还原时用哪个重建函数。
	FieldType Field = "type"
	// FieldKey 是每一层的关键参数，例如 id、orderId、page，决定页面实例身份。
	FieldKey Field = "key"
	// FieldForm 是每一层的关键表单草稿，例如正文、搜索词。
	FieldForm Field = "form"
	// FieldScroll 是每一层按区域的滚动位置。
	FieldScroll Field = "scroll"
)

// allFields 是持久化字段的稳定顺序，报告与实验按此排列。
var allFields = []Field{FieldStack, FieldRoute, FieldType, FieldKey, FieldForm, FieldScroll}

// Fields 返回全部持久化字段的副本。
func Fields() []Field {
	out := make([]Field, len(allFields))
	copy(out, allFields)
	return out
}

// Label 返回字段的中文名称，用于报告与实验输出。
func (f Field) Label() string {
	switch f {
	case FieldStack:
		return "导航栈"
	case FieldRoute:
		return "路由"
	case FieldType:
		return "页面类型"
	case FieldKey:
		return "关键参数"
	case FieldForm:
		return "关键表单"
	case FieldScroll:
		return "滚动位置"
	default:
		return string(f)
	}
}

// Layer 是导航栈中的一层。
//
// 必须持久化的字段：Type（分派重建函数）、Route（重建地址）、Key（实例身份，
// 缺参数就无法区分同路由的不同页面）、Scroll（区域偏移）、Form（关键表单草稿）。
type Layer struct {
	Type   string            `json:"type"`
	Route  string            `json:"route"`
	Key    map[string]string `json:"key,omitempty"`
	Scroll map[string]int    `json:"scroll,omitempty"`
	Form   map[string]string `json:"form,omitempty"`
}

// Clone 深拷贝一层，避免调用方或实验修改共享的 map。
func (l Layer) Clone() Layer {
	return Layer{
		Type:   l.Type,
		Route:  l.Route,
		Key:    cloneStrings(l.Key),
		Scroll: cloneInts(l.Scroll),
		Form:   cloneStrings(l.Form),
	}
}

// Scene 是一份完整的页面现场。
//
// Top 指向导航栈中当前可见的一层；通常等于 len(Layers)-1，但保留该字段是为了
// 支持“已压入但未展示”的前进栈。还原必须从第 0 层开始逐层重建，不能只重建
// Top，否则返回链上会缺页。
type Scene struct {
	Version   int     `json:"version"`
	SavedAtMS int64   `json:"savedAtMS"`
	Top       int     `json:"top"`
	Layers    []Layer `json:"layers"`
}

// Depth 返回导航栈深度。
func (s *Scene) Depth() int {
	if s == nil {
		return 0
	}
	return len(s.Layers)
}

// TopLayer 返回当前可见的一层。
func (s *Scene) TopLayer() (Layer, bool) {
	if s == nil || s.Top < 0 || s.Top >= len(s.Layers) {
		return Layer{}, false
	}
	return s.Layers[s.Top].Clone(), true
}

// Clone 深拷贝整份现场。
func (s *Scene) Clone() *Scene {
	if s == nil {
		return nil
	}
	out := &Scene{Version: s.Version, SavedAtMS: s.SavedAtMS, Top: s.Top}
	if s.Layers != nil {
		out.Layers = make([]Layer, len(s.Layers))
		for i, l := range s.Layers {
			out.Layers[i] = l.Clone()
		}
	}
	return out
}

// Strip 返回去掉指定字段的现场副本，不修改原现场。
//
// 这是“少存一个字段”实验的实现基础：真实持久化漏字段时，读回来的现场就是
// 对应字段为空的形状。去掉 FieldStack 时整份栈消失，等价于宿主只能重进首页。
func Strip(s *Scene, fields ...Field) *Scene {
	out := s.Clone()
	if out == nil {
		return nil
	}
	for _, f := range fields {
		if f == FieldStack {
			out.Layers = nil
			out.Top = 0
			continue
		}
		for i := range out.Layers {
			switch f {
			case FieldRoute:
				out.Layers[i].Route = ""
			case FieldType:
				out.Layers[i].Type = ""
			case FieldKey:
				out.Layers[i].Key = nil
			case FieldForm:
				out.Layers[i].Form = nil
			case FieldScroll:
				out.Layers[i].Scroll = nil
			}
		}
	}
	return out
}

// validate 检查现场的结构完整性。页面类型、路由与各字段留到还原阶段逐层
// 报告，这样“少存一个字段”不会在解码时被静默吞掉，而是能在还原结果里
// 明确定位到第几层缺了什么。
func (s *Scene) validate() error {
	if s == nil {
		return ErrEmptyScene
	}
	if s.Version != 0 && s.Version != Version {
		return errf("%w: got %d want %d", ErrVersion, s.Version, Version)
	}
	if len(s.Layers) == 0 {
		return ErrEmptyScene
	}
	if s.Top < 0 || s.Top >= len(s.Layers) {
		return errf("%w: top=%d depth=%d", ErrBadScene, s.Top, len(s.Layers))
	}
	for i, l := range s.Layers {
		for region, off := range l.Scroll {
			if region == "" {
				return errf("%w: 第 %d 层滚动区域为空", ErrBadScene, i)
			}
			if off < 0 {
				return errf("%w: 第 %d 层区域 %q 偏移为负 %d", ErrBadScene, i, region, off)
			}
		}
	}
	return nil
}

// Encode 序列化现场，写出前先做结构校验。Version 为零时补成当前版本。
func Encode(s *Scene) ([]byte, error) {
	if s != nil && s.Version == 0 {
		s = s.Clone()
		s.Version = Version
	}
	if err := s.validate(); err != nil {
		return nil, err
	}
	return json.Marshal(s)
}

// Decode 反序列化现场并做结构校验。零版本按当前版本读取；其他版本拒绝，
// 避免用新代码误读旧字段布局。
func Decode(data []byte) (*Scene, error) {
	var s Scene
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, errf("%w: %v", ErrBadScene, err)
	}
	if s.Version == 0 {
		s.Version = Version
	}
	if err := s.validate(); err != nil {
		return nil, err
	}
	return &s, nil
}

// SortedKeys 返回 map 的键，用于稳定输出与比较。
func SortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortStrings(xs []string) { sort.Strings(xs) }

func errf(format string, args ...any) error { return fmt.Errorf(format, args...) }

func cloneStrings(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func cloneInts(m map[string]int) map[string]int {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]int, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
