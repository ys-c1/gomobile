package scene

import "gomobile/internal/model"

// ErrUnsupportedPage 表示某页面类型没有注册重建函数，且宿主拒绝降级。
var ErrUnsupportedPage = model.ErrBadOption

// 页面类型常量。现场持久化的是这里的字符串；新增页面类型时，必须同时注册
// 重建函数并声明关键参数，否则还原会走 fallback 或根本无法重建。
const (
	PageHome    = "home"
	PageList    = "list"
	PageDetail  = "detail"
	PageEditor  = "editor"
	PageProfile = "profile"
)

// DemoRules 是示例应用的还原规则：路由到页面类型，以及每类页面的实例参数。
// 生产应用按实际路由表补齐；规则缺项会让还原退化。
func DemoRules() Rules {
	return Rules{
		Types: map[string]string{
			"/home":    PageHome,
			"/list":    PageList,
			"/item/":   PageDetail,
			"/order/":  PageDetail,
			"/editor/": PageEditor,
			"/profile": PageProfile,
		},
		DefaultType: PageHome,
		KeyParams: map[string][]string{
			// 首页是单例：显式声明空集合，表示不靠参数区分。
			PageHome:    {},
			PageList:    {"tab", "page"},
			PageDetail:  {"id"},
			PageEditor:  {"draftId"},
			PageProfile: {"uid"},
		},
		DefaultKeyParams: []string{"id"},
	}
}

// NewDemoRegistry 建示例应用的分派器，并注册每个页面类型的重建函数。
func NewDemoRegistry() (*Registry, error) {
	r, err := NewRegistry(DemoRules(), func(shell Shell, l Layer) (Page, error) {
		// 未注册类型的降级：建一个空壳页，并明确标记为空白。
		shell.Blank(-1, l.Type)
		return nil, ErrUnsupportedPage
	})
	if err != nil {
		return nil, err
	}
	for typ := range map[string]bool{
		PageHome: true, PageList: true, PageDetail: true,
		PageEditor: true, PageProfile: true,
	} {
		typ := typ
		if err := r.Register(typ, func(shell Shell, l Layer) (Page, error) {
			return &MemPage{typ: typ, route: l.Route, key: l.Key, form: l.Form},
				nil
		}); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// MemPage 是内存页面，供测试与演示使用。滚动位置与表单在重建时由 Layer
// 带入，因此“带字段”与“不带字段”的差别可以直接观测。
type MemPage struct {
	typ    string
	route  string
	key    map[string]string
	form   map[string]string
	scroll map[string]int
}

// NewMemPage 建一页。
func NewMemPage(typ, route string, key map[string]string) *MemPage {
	return &MemPage{typ: typ, route: route, key: cloneStrings(key), scroll: map[string]int{}, form: map[string]string{}}
}

// Type 实现 Page。
func (p *MemPage) Type() string { return p.typ }

// Route 实现 Page。
func (p *MemPage) Route() string { return p.route }

// ScrollTo 实现 Page。
func (p *MemPage) ScrollTo(region string, offset int) {
	if p.scroll == nil {
		p.scroll = map[string]int{}
	}
	p.scroll[region] = offset
}

// ScrollPosition 实现 Page。
func (p *MemPage) ScrollPosition(region string) int { return p.scroll[region] }

// Form 实现 Page。
func (p *MemPage) Form(field string) string { return p.form[field] }

// SetForm 由重建函数写入草稿；现场里的 Form 是只读输入。
func (p *MemPage) SetForm(field, value string) {
	if p.form == nil {
		p.form = map[string]string{}
	}
	p.form[field] = value
}

// MemHost 是内存宿主：记录压栈序列与白屏事件，供测试断言。
type MemHost struct {
	// Stack 是压栈顺序，还原后应等于现场页面栈按顺序重建的结果。
	Stack []Page
	// Blanks 记录每次白屏上报。
	Blanks []BlankEvent
	// Pops 记录清栈次数。
	Pops int
}

// BlankEvent 是一次白屏上报。
type BlankEvent struct {
	Layer int
	Type  string
}

// Push 实现 Shell。
func (h *MemHost) Push(p Page) { h.Stack = append(h.Stack, p) }

// PopAll 实现 Shell。
func (h *MemHost) PopAll() {
	h.Stack = nil
	h.Pops++
}

// Blank 实现 Shell。
func (h *MemHost) Blank(layer int, typ string) {
	h.Blanks = append(h.Blanks, BlankEvent{Layer: layer, Type: typ})
}

// Back 模拟一次返回：弹出栈顶。
func (h *MemHost) Back() (Page, bool) {
	if len(h.Stack) == 0 {
		return nil, false
	}
	p := h.Stack[len(h.Stack)-1]
	h.Stack = h.Stack[:len(h.Stack)-1]
	return p, true
}
