package scene

import "strings"

// Rebuilder 按页面类型重建一层界面。
//
// 每个页面类型只注册一个重建函数，由 Registry 按层的 Type 分派。重建函数
// 拿到的 Layer 是现场副本，可以放心读取，不需要也不应该修改持久化数据。
type Rebuilder func(shell Shell, l Layer) (Page, error)

// Page 是重建后的一层界面。ScrollTo 与 Form 是该层对外可观测的状态，
// 测试与实验据此判断“是否跳回顶部”“表单草稿是否还在”。
type Page interface {
	Type() string
	Route() string
	// ScrollTo 还原某区域的偏移；区域不存在时忽略。
	ScrollTo(region string, offset int)
	// ScrollPosition 返回某区域的当前偏移。
	ScrollPosition(region string) int
	// Form 返回表单字段的当前值；空字符串表示没有草稿。
	Form(field string) string
}

// Shell 是宿主抽象：Registry 只通过它压栈、清栈和上报白屏，不直接触碰原生
// 视图。真机上由宿主包一层 Navigation；测试与实验用 MemHost。
type Shell interface {
	// Push 把页面压入导航栈。还原时从第 0 层开始逐层调用。
	Push(p Page)
	// PopAll 清空导航栈，一次还原从空栈开始。
	PopAll()
	// Blank 上报一层白屏：该层重建失败，没有可展示内容。
	Blank(layer int, typ string)
}

// Registry 按页面类型分派重建函数。
//
// 规则必须为每个页面类型声明恰好能区分实例的关键参数；分派与去重都依赖它。
type Registry struct {
	rules    Rules
	builds   map[string]Rebuilder
	fallback Rebuilder
	recorder *BuildRecorder // 可选的调用记录器，实验使用
}

// Rules 把路由映射到页面类型，并给出该类型的关键参数集合。
//
// Types 按路由前缀配置，最长前缀优先；DefaultType 用于未匹配路由。
// KeyParams 必须恰好等于能区分页面实例的参数：多一个会把同一页面拆成多个，
// 少一个会把不同页面误合并。
type Rules struct {
	Types            map[string]string
	DefaultType      string
	KeyParams        map[string][]string
	DefaultKeyParams []string
}

// TypeOf 返回路由对应的页面类型，最长前缀优先。
func (r Rules) TypeOf(route string) string {
	best := -1
	var typ string
	for prefix, t := range r.Types {
		if strings.HasPrefix(route, prefix) && len(prefix) > best {
			best, typ = len(prefix), t
		}
	}
	if best < 0 {
		return r.DefaultType
	}
	return typ
}

// KeyFields 返回页面类型的关键参数字段。
func (r Rules) KeyFields(typ string) []string {
	if fields, ok := r.KeyParams[typ]; ok {
		return fields
	}
	return r.DefaultKeyParams
}

// Validate 检查规则完整。缺类型映射会让重建无法分派；缺关键参数会让同类
// 页面被误合并。
func (r Rules) Validate() error {
	if len(r.Types) == 0 && r.DefaultType == "" {
		return errf("%w: 未配置页面类型，无法分派重建", ErrBadScene)
	}
	for prefix, typ := range r.Types {
		if prefix == "" || typ == "" {
			return errf("%w: 类型映射 %q->%q 非法", ErrBadScene, prefix, typ)
		}
	}
	if len(r.KeyParams) == 0 && len(r.DefaultKeyParams) == 0 {
		return errf("%w: 未配置关键参数，同类页面会被误合并", ErrBadScene)
	}
	for typ, fields := range r.KeyParams {
		if typ == "" {
			return errf("%w: 类型为空", ErrBadScene)
		}
		for _, f := range fields {
			if f == "" {
				return errf("%w: 类型 %q 的关键参数为空字符串", ErrBadScene, typ)
			}
		}
	}
	for _, f := range r.DefaultKeyParams {
		if f == "" {
			return errf("%w: 默认关键参数为空字符串", ErrBadScene)
		}
	}
	return nil
}

// NewRegistry 建分派器。fallback 用于没有注册重建函数的类型：它必须返回
// 错误或一个明确的降级页面，不能被当成“任意页面”，否则会掩盖类型缺失。
func NewRegistry(rules Rules, fallback Rebuilder) (*Registry, error) {
	if err := rules.Validate(); err != nil {
		return nil, err
	}
	if fallback == nil {
		return nil, errf("%w: 缺少默认重建函数", ErrBadScene)
	}
	return &Registry{rules: rules, builds: map[string]Rebuilder{}, fallback: fallback}, nil
}

// Register 为页面类型注册重建函数。同一种页面只允许一份重建实现，重复注册
// 直接覆盖，保证“同种页面只重建一份”不会出现两套分派。
func (r *Registry) Register(typ string, b Rebuilder) error {
	if typ == "" || b == nil {
		return errf("%w: 页面类型或重建函数为空", ErrBadScene)
	}
	r.builds[typ] = b
	return nil
}

// SetRecorder 挂上重建调用记录器；传 nil 关闭记录。仅供实验统计使用。
func (r *Registry) SetRecorder(rec *BuildRecorder) { r.recorder = rec }

// Recorder 返回当前记录器。
func (r *Registry) Recorder() *BuildRecorder { return r.recorder }

// TypeOf 暴露路由到页面类型的映射，便于宿主从深链构造现场。
func (r *Registry) TypeOf(route string) string { return r.rules.TypeOf(route) }

// Registered 返回已注册的页面类型，稳定顺序。
func (r *Registry) Registered() []string {
	out := make([]string, 0, len(r.builds))
	for t := range r.builds {
		out = append(out, t)
	}
	sortStrings(out)
	return out
}

// KeyOf 计算一层的实例身份：页面类型 + 路由 + 该类型的关键参数。
//
// 这里不按路由推断类型：类型本身是持久化字段，缺失即无法分派，不能靠猜测
// 掩盖（否则改路由或复用路由时就会还原出错误页面）。关键参数缺失时按空值
// 参与身份计算，与空串参数同键。
func (r *Registry) KeyOf(l Layer) string {
	var b strings.Builder
	b.WriteString(l.Type)
	b.WriteByte(0)
	b.WriteString(l.Route)
	for _, f := range r.rules.KeyFields(l.Type) {
		b.WriteByte('?')
		b.WriteString(f)
		b.WriteByte('=')
		b.WriteString(l.Key[f])
	}
	return b.String()
}

// Restore 按页面栈逐层重建现场。
//
// 逐层重建而不是只建栈顶：每一层都要压入导航栈，返回链才与保存前一致；
// 只还原栈顶会让返回逻辑找不到中间层。同一页面实例只重建一份。
func (r *Registry) Restore(s *Scene, shell Shell) (*Report, error) {
	return r.RestoreWith(s, shell, nil)
}

// RestoreWith 在还原时屏蔽若干持久化字段，用于量化“少存一个字段”的后果。
// 屏蔽只作用于内存副本，不修改传入现场。
func (r *Registry) RestoreWith(s *Scene, shell Shell, skip []Field) (*Report, error) {
	if s == nil {
		rep := &Report{Err: ErrEmptyScene, White: true}
		return rep, rep.Err
	}
	if shell == nil {
		return nil, errf("%w: 缺少宿主", ErrBadScene)
	}
	view := s.Clone()
	if len(skip) > 0 {
		view = Strip(view, skip...)
	}

	rep := newReport(view, skip)
	if err := view.validate(); err != nil {
		rep.Err = err
		rep.White = true
		return rep, err
	}

	shell.PopAll()
	byKey := map[string]Page{}

	for i, saved := range s.Layers {
		layer := view.Layers[i]
		rec := &LayerRepair{Index: i, Type: layer.Type}

		// 先核对字段缺失，报告据此说明“少存了什么”。类型是分派依据，
		// 缺失时只能走 fallback，不允许按路由猜。
		if layer.Type == "" {
			rec.Missing = append(rec.Missing, FieldType)
		}
		if layer.Route == "" {
			rec.Missing = append(rec.Missing, FieldRoute)
		}
		if len(layer.Key) == 0 {
			rec.Missing = append(rec.Missing, FieldKey)
		}
		if len(layer.Scroll) == 0 {
			rec.Missing = append(rec.Missing, FieldScroll)
		}
		if len(layer.Form) == 0 {
			rec.Missing = append(rec.Missing, FieldForm)
		}

		key := r.KeyOf(layer)
		if p, ok := byKey[key]; ok {
			// 同一页面实例已重建过：复用同一份页面对象，但按出现位置再次
			// 压栈，保证导航栈深度与返回链不变。
			rec.Reused = true
			rep.Reused++
			shell.Push(p)
			r.applyScroll(p, layer)
			rep.Pages = append(rep.Pages, p)
			rep.Layers = append(rep.Layers, rec)
			r.markTopFidelity(rep, rec, saved, layer, p)
			continue
		}

		builder := r.builds[layer.Type]
		if builder == nil {
			builder = r.fallback
			rec.FallbackBuild = true
		}
		if r.recorder != nil {
			r.recorder.add(key, layer.Type)
		}
		p, err := builder(shell, Layer{
			Type: layer.Type, Route: layer.Route, Key: layer.Key,
			Scroll: layer.Scroll, Form: layer.Form,
		})
		if err != nil {
			rec.BuildErr = err
			rep.BuildFailed++
			rep.BlankLayers = append(rep.BlankLayers, i)
			if rep.Err == nil {
				rep.Err = errf("第 %d 层重建失败：%w", i, err)
			}
			rep.Pages = append(rep.Pages, nil)
			rep.Layers = append(rep.Layers, rec)
			shell.Blank(i, layer.Type)
			r.markTopFidelity(rep, rec, saved, layer, nil)
			continue
		}

		rec.Built = true
		rep.Built++
		byKey[key] = p
		shell.Push(p)
		r.applyScroll(p, layer)
		rep.Pages = append(rep.Pages, p)
		rep.Layers = append(rep.Layers, rec)
		r.markTopFidelity(rep, rec, saved, layer, p)
	}

	rep.Depth = len(view.Layers)
	rep.Top = view.Top
	if rep.Top >= 0 && rep.Top < len(rep.Pages) {
		rep.TopPage = rep.Pages[rep.Top]
		rep.White = rep.TopPage == nil
	} else {
		rep.White = true
	}
	return rep, rep.Err
}

// applyScroll 逐区域还原偏移。字段缺失时页面停在顶部。
func (r *Registry) applyScroll(p Page, l Layer) {
	for _, region := range SortedKeys(l.Scroll) {
		p.ScrollTo(region, l.Scroll[region])
	}
}

// markTopFidelity 比较“保存时的层”与“这次拿到的页面”，记录滚动跳顶与
// 表单丢失。它不把缺字段当错误：缺字段是实验输入，报告只负责如实计数。
func (r *Registry) markTopFidelity(rep *Report, rec *LayerRepair, saved, got Layer, p Page) {
	if hasPositive(saved.Scroll) {
		jumped := p == nil
		if p != nil {
			for region, off := range saved.Scroll {
				if off > 0 && p.ScrollPosition(region) == 0 {
					jumped = true
				}
			}
		}
		if jumped {
			rec.TopJumped = true
			rep.LayerJumps++
		}
	}
	if len(saved.Form) > 0 {
		lost := p == nil
		if p != nil {
			for field, want := range saved.Form {
				if p.Form(field) != want {
					lost = true
				}
			}
		}
		if lost {
			rec.FormLost = true
			rep.LayerFormsLost++
		}
	}
}

func hasPositive(m map[string]int) bool {
	for _, v := range m {
		if v > 0 {
			return true
		}
	}
	return false
}
