package scene

import (
	"fmt"
	"sort"
	"strings"
)

// Session 是一次可回放的会话：进程被回收前用户正在使用的页面现场。
type Session struct {
	ID    string
	Scene *Scene
}

// Workload 返回实验用的固定会话集。分布模拟线上：多数会话停在首页，
// 少数停在列表、详情、编辑器或资料页；深度 1 到 4 不等，并包含重复打开的
// 同一页面实例，用来检验“同一种页面只重建一份”。
func Workload() []Session {
	h := func(scroll, form int) Layer {
		ly := Layer{Type: PageHome, Route: "/home"}
		if scroll > 0 {
			ly.Scroll = map[string]int{"feed": scroll}
		}
		if form > 0 {
			ly.Form = map[string]string{"search": fmt.Sprintf("草稿%d", form)}
		}
		return ly
	}
	l := func(tab, page string, scroll int) Layer {
		ly := Layer{Type: PageList, Route: "/list", Key: map[string]string{"tab": tab, "page": page}}
		if scroll > 0 {
			ly.Scroll = map[string]int{"grid": scroll}
		}
		return ly
	}
	d := func(id string, scroll int) Layer {
		ly := Layer{Type: PageDetail, Route: "/item/" + id, Key: map[string]string{"id": id}}
		if scroll > 0 {
			ly.Scroll = map[string]int{"reviews": scroll}
		}
		return ly
	}
	e := func(draft, body string) Layer {
		ly := Layer{Type: PageEditor, Route: "/editor/" + draft, Key: map[string]string{"draftId": draft}}
		if body != "" {
			ly.Form = map[string]string{"body": body}
		}
		return ly
	}
	pr := func(uid string, scroll int) Layer {
		ly := Layer{Type: PageProfile, Route: "/profile", Key: map[string]string{"uid": uid}}
		if scroll > 0 {
			ly.Scroll = map[string]int{"feed": scroll}
		}
		return ly
	}
	scene := func(top int, layers ...Layer) *Scene {
		return &Scene{Version: Version, Top: top, Layers: layers}
	}

	// 18 个会话停在首页：不还原时不会白屏，但会丢滚动与表单。
	homeOnly := []Session{
		{"H01", scene(0, h(320, 1))},
		{"H02", scene(0, h(0, 0))},
		{"H03", scene(3, h(120, 0), l("all", "1", 0), l("all", "2", 0), h(120, 0))},
		{"H04", scene(2, h(0, 0), d("42", 0), h(0, 0))},
		{"H05", scene(3, h(200, 2), l("all", "1", 0), d("43", 0), h(200, 2))},
		{"H06", scene(0, h(0, 0))},
		{"H07", scene(0, h(640, 3))},
		{"H08", scene(2, h(0, 0), pr("u9", 0), h(0, 0))},
		{"H09", scene(0, h(900, 0))},
		{"H10", scene(0, h(0, 0))},
		{"H11", scene(3, h(75, 0), l("all", "1", 0), l("all", "2", 0), h(75, 0))},
		{"H12", scene(0, h(48, 0))},
		{"H13", scene(2, h(300, 0), e("d3", "草稿三"), h(300, 0))},
		{"H14", scene(0, h(0, 0))},
		{"H15", scene(2, h(1200, 0), d("45", 0), h(1200, 0))},
		{"H16", scene(0, h(0, 0))},
		{"H17", scene(2, h(80, 5), pr("u1", 0), h(80, 5))},
		{"H18", scene(0, h(160, 0))},
	}
	// 7 个会话停在非首页页面：不还原时全部落回首页，即白屏。
	deep := []Session{
		{"N01", scene(1, h(0, 0), l("all", "2", 1400))},
		{"N02", scene(1, h(0, 0), d("42", 2100))},
		{"N03", scene(3, h(0, 0), l("all", "1", 0), d("43", 0), e("d1", "未写完的草稿"))},
		{"N04", scene(1, h(0, 0), pr("u7", 0))},
		{"N05", scene(2, h(0, 0), d("51", 0), l("all", "3", 900))},
		{"N06", scene(1, h(0, 0), e("d2", "订单备注"))},
		{"N07", scene(3, h(0, 0), l("all", "2", 0), d("44", 0), l("all", "2", 350))},
	}
	return append(homeOnly, deep...)
}

// RequiredKeys 返回各页面类型为确定“显示哪一条数据”所必需的关键参数。
//
// 只列无法从路由里读出的参数：详情页的 id、草稿页的 draftId、资料页的 uid
// 都已经写在路由里，存不存关键参数都不影响页面内容；列表页的页码与标签
// 只存在于参数里，缺了它页面不知道该显示哪一屏，因此必须持久化。
func RequiredKeys() map[string][]string {
	return map[string][]string{
		PageHome:    nil,
		PageList:    {"tab", "page"},
		PageDetail:  nil,
		PageEditor:  nil,
		PageProfile: nil,
	}
}

// Stats 是一次还原尝试的汇总。白屏只看栈顶：栈顶没能还原成原来的页面，
// 用户第一眼看到的就是空白或错页；其余项只在非白屏会话里统计。
type Stats struct {
	Name     string
	Skipped  []Field
	Sessions int
	// White 是栈顶未能还原为原页面的会话数。
	White int
	// LandedHome 是其中落回首页而非原页面的会话数。
	LandedHome int
	// Jumps 是滚动偏移丢失、停在顶部的会话数。
	Jumps int
	// FormsLost 是关键表单内容丢失的会话数。
	FormsLost int
	// BackMismatch 是返回链深度或顺序与保存前不一致的会话数。
	BackMismatch int
	// MergedPairs 是结构上被错误合并的页面实例对数。
	MergedPairs int
	// BuildCalls 是重建函数调用总次数；DuplicateBuilds 是同一实例被重建
	// 超过一次的层数（应为 0）。
	BuildCalls      int
	DuplicateBuilds int
	// ReusedLayers 是命中同一实例复用、未重复建对象的层数。
	ReusedLayers int
	// Intact 是现场完全还原（不白屏、滚动与表单都在、返回链完整）的会话数。
	Intact int
	// Errs 是还原返回错误的会话数。
	Errs int
}

// WhiteRate 返回白屏占比。
func (s Stats) WhiteRate() float64 {
	if s.Sessions == 0 {
		return 0
	}
	return float64(s.White) / float64(s.Sessions)
}

// IntactRate 返回现场完全还原的占比。
func (s Stats) IntactRate() float64 {
	if s.Sessions == 0 {
		return 0
	}
	return float64(s.Intact) / float64(s.Sessions)
}

// BuildRecorder 记录重建函数调用。
type BuildRecorder struct {
	ByKey  map[string]int
	ByType map[string]int
	Calls  int
}

func NewBuildRecorder() *BuildRecorder {
	return &BuildRecorder{ByKey: map[string]int{}, ByType: map[string]int{}}
}

func (r *BuildRecorder) add(key, typ string) {
	r.Calls++
	r.ByKey[key]++
	r.ByType[typ]++
}

func (r *BuildRecorder) reset() {
	r.ByKey = map[string]int{}
	r.ByType = map[string]int{}
	r.Calls = 0
}

// NewWorkloadRegistry 建实验用分派器：每个页面类型注册一个重建函数；类型
// 未注册或路由缺失时返回错误，该层没有内容。调用次数始终记录。
func NewWorkloadRegistry() (*Registry, error) {
	return NewWorkloadRegistryWithRecorder(NewBuildRecorder())
}

// routeCarries 判断某关键参数的值是否已经能从路由里读出来，例如
// /item/42 的 id=42、/editor/d1 的 draftId=d1。
func routeCarries(route, field string) bool {
	if route == "" {
		return false
	}
	switch field {
	case "id", "draftId":
		seg := route[strings.LastIndex(route, "/")+1:]
		return seg != ""
	}
	return false
}

// NewWorkloadRegistryWithRecorder 同上，并挂上重建调用记录器。
func NewWorkloadRegistryWithRecorder(rec *BuildRecorder) (*Registry, error) {
	reg, err := NewRegistry(DemoRules(), func(shell Shell, l Layer) (Page, error) {
		if l.Type == "" {
			return nil, fmt.Errorf("%w: 页面类型缺失，无法分派重建", ErrUnsupportedPage)
		}
		return nil, fmt.Errorf("%w: 页面类型 %q 未注册重建函数", ErrUnsupportedPage, l.Type)
	})
	if err != nil {
		return nil, err
	}
	required := RequiredKeys()
	types := make([]string, 0, len(required))
	for typ := range required {
		types = append(types, typ)
	}
	sort.Strings(types)
	for _, typ := range types {
		typ := typ
		if err := reg.Register(typ, func(shell Shell, l Layer) (Page, error) {
			if l.Route == "" {
				return nil, fmt.Errorf("%w: 页面类型 %q 缺少路由", ErrUnsupportedPage, typ)
			}
			// 关键参数缺失时页面仍能建出来，但不知道自己该显示哪一屏；
			// 这种情况由 classify 的 sameIdentity 判为“内容未对上”。
			p := NewMemPage(typ, l.Route, l.Key)
			for k, v := range l.Form {
				p.SetForm(k, v)
			}
			for k, v := range l.Scroll {
				p.ScrollTo(k, v)
			}
			return p, nil
		}); err != nil {
			return nil, err
		}
	}
	if rec != nil {
		reg.SetRecorder(rec)
	}
	return reg, nil
}

// RunFull 完整还原：保存全部字段，按页面栈逐层重建。
func RunFull(reg *Registry, sessions []Session) Stats {
	return run(reg, sessions, "完整还原", nil)
}

// RunNoRestore 事故版本：不还原现场，宿主只重进首页。
func RunNoRestore(reg *Registry, sessions []Session) Stats {
	out := Stats{Name: "不还原", Sessions: len(sessions)}
	for _, sess := range sessions {
		host := &MemHost{}
		host.PopAll()
		host.Push(NewMemPage(PageHome, "/home", nil))
		out.absorb(reg.classify(sess.Scene, host, nil))
	}
	return out
}

// RunSkipLayers 模拟“只还原栈顶、跳层”的还原：栈顶内容可能正确，但导航栈
// 只剩一层，返回逻辑与保存前不一致。
func RunSkipLayers(reg *Registry, sessions []Session) Stats {
	out := Stats{Name: "只还原栈顶", Sessions: len(sessions)}
	for _, sess := range sessions {
		host := &MemHost{}
		host.PopAll()
		top := sess.Scene.Layers[sess.Scene.Top]
		b := reg.builds[top.Type]
		if b == nil {
			out.White++
			out.Errs++
			continue
		}
		p, err := b(host, top.Clone())
		if err != nil {
			out.White++
			out.Errs++
			continue
		}
		host.Push(p)
		out.BuildCalls++
		out.absorb(reg.classify(sess.Scene, host, nil))
	}
	return out
}

// RunNoScroll 模拟“只还原栈、不存滚动位置”的版本。
func RunNoScroll(reg *Registry, sessions []Session) Stats {
	skip := []Field{FieldScroll}
	return run(reg, sessions, "只还原栈（不存滚动）", skip)
}

// RunAblation 在完整还原的基础上屏蔽一个持久化字段，统计白屏次数与状态丢失。
func RunAblation(reg *Registry, sessions []Session, skip Field) Stats {
	return run(reg, sessions, "缺少"+skip.Label(), []Field{skip})
}

func run(reg *Registry, sessions []Session, name string, skip []Field) Stats {
	out := Stats{Name: name, Skipped: append([]Field(nil), skip...), Sessions: len(sessions)}
	rec := reg.recorder
	for _, sess := range sessions {
		if rec != nil {
			rec.reset()
		}
		host := &MemHost{}
		rep, err := reg.RestoreWith(sess.Scene, host, skip)
		if rec != nil {
			out.BuildCalls += rec.Calls
			out.DuplicateBuilds += duplicates(rec)
		}
		if err != nil {
			out.Errs++
		}
		if len(skip) > 0 && skip[0] == FieldStack {
			// 没有页面栈：宿主只能重进首页。是否白屏由“原栈顶是不是首页”
			// 决定，因此仍用同一套身份比较。
			host = &MemHost{}
			host.PopAll()
			host.Push(NewMemPage(PageHome, "/home", nil))
		}
		out.absorb(reg.classify(sess.Scene, host, skip))
		if rep != nil {
			out.ReusedLayers += rep.Reused
		}
	}
	return out
}

func duplicates(rec *BuildRecorder) int {
	n := 0
	for _, c := range rec.ByKey {
		if c > 1 {
			n += c - 1
		}
	}
	return n
}

// classify 比较“保存时的原现场”与“实际落地的导航栈”，按会话给出一组布尔结论。
// 白屏基准始终是原现场：少存的字段改变了输入，但用户期待看到的仍是原来那一页。
func (r *Registry) classify(saved *Scene, host *MemHost, skip []Field) assessment {
	var a assessment
	origTop := saved.Layers[saved.Top]
	visible := topPage(host)
	a.mergedPairs = MergedPairs(saved, skip, r)

	if !sameIdentity(r, origTop, visible) {
		a.white = true
		if visible != nil && visible.Type() == PageHome && origTop.Type != PageHome {
			a.landedHome = true
		}
		return a
	}

	if hasPositive(origTop.Scroll) {
		for region, want := range origTop.Scroll {
			if want > 0 && visible.ScrollPosition(region) != want {
				a.jump = true
			}
		}
	}
	if len(origTop.Form) > 0 {
		for field, want := range origTop.Form {
			if visible.Form(field) != want {
				a.formLost = true
			}
		}
	}
	if !sameSequence(r, saved, host) {
		a.backMismatch = true
	}
	return a
}

type assessment struct {
	white        bool
	landedHome   bool
	jump         bool
	formLost     bool
	backMismatch bool
	mergedPairs  int
}

func (s *Stats) absorb(a assessment) {
	s.MergedPairs += a.mergedPairs
	if a.white {
		s.White++
		if a.landedHome {
			s.LandedHome++
		}
		return
	}
	if a.jump {
		s.Jumps++
	}
	if a.formLost {
		s.FormsLost++
	}
	if a.backMismatch {
		s.BackMismatch++
	}
	if !a.jump && !a.formLost && !a.backMismatch && a.mergedPairs == 0 {
		s.Intact++
	}
}

func topPage(host *MemHost) Page {
	if len(host.Stack) == 0 {
		return nil
	}
	return host.Stack[len(host.Stack)-1]
}

// sameIdentity 判断落地页面是否仍是保存时的“那一页”。
//
// 路由里已经带着的字段（/item/42 的 id）不要求再存 Key；只有无法从路由
// 读出的关键参数（列表的 tab/page、资料的 uid）才必须对上，否则内容会错。
func sameIdentity(r *Registry, l Layer, p Page) bool {
	mp, ok := p.(*MemPage)
	if !ok || mp == nil {
		return false
	}
	if mp.typ != l.Type || mp.route != l.Route {
		return false
	}
	for _, f := range r.rules.KeyFields(l.Type) {
		if routeCarries(l.Route, f) {
			continue
		}
		if mp.key[f] != l.Key[f] {
			return false
		}
	}
	return true
}

func sameSequence(r *Registry, saved *Scene, host *MemHost) bool {
	if len(host.Stack) != len(saved.Layers) {
		return false
	}
	for i, p := range host.Stack {
		if !sameIdentity(r, saved.Layers[i], p) {
			return false
		}
	}
	return true
}

// MergedPairs 统计“原现场里不同身份、但屏蔽字段后并成同一身份”的实例对数。
func MergedPairs(saved *Scene, skip []Field, r *Registry) int {
	view := saved.Clone()
	if len(skip) > 0 {
		view = Strip(view, skip...)
	}
	orig := map[string]bool{}
	for _, l := range saved.Layers {
		orig[r.KeyOf(l)] = true
	}
	now := map[string]bool{}
	for _, l := range view.Layers {
		now[r.KeyOf(l)] = true
	}
	if len(view.Layers) == 0 || len(orig) <= len(now) {
		return 0
	}
	return len(orig) - len(now)
}
