package scene

import (
	"errors"
	"testing"
)

func (p *MemPage) keyValue(f string) string { return p.key[f] }

func TestRestoreRebuildsEveryLayer(t *testing.T) {
	reg := newTestRegistry(t)
	s := sampleScene()
	host := &MemHost{}
	rep, err := reg.Restore(s, host)
	if err != nil {
		t.Fatal(err)
	}
	if rep.White || rep.Built != 4 || rep.Reused != 0 {
		t.Fatalf("应完整重建 4 层：white=%v built=%d reused=%d", rep.White, rep.Built, rep.Reused)
	}
	if got, want := len(host.Stack), 4; got != want {
		t.Fatalf("导航栈深度应为 %d，实为 %d", want, got)
	}
	// 逐层顺序与保存前一致，返回链才完整。
	for i, l := range s.Layers {
		p, ok := host.Stack[i].(*MemPage)
		if !ok || p.typ != l.Type || p.route != l.Route {
			t.Fatalf("第 %d 层顺序不对：%+v", i, host.Stack[i])
		}
	}
	if rep.TopPage == nil || rep.TopPage.Type() != PageEditor {
		t.Fatalf("栈顶应为编辑器，实为 %v", rep.TopPage)
	}
}

func TestRestoreScrollAndForm(t *testing.T) {
	reg := newTestRegistry(t)
	host := &MemHost{}
	rep, err := reg.Restore(sampleScene(), host)
	if err != nil {
		t.Fatal(err)
	}
	if rep.LayerJumps != 0 || rep.LayerFormsLost != 0 {
		t.Fatalf("不应丢滚动或表单：jumps=%d forms=%d", rep.LayerJumps, rep.LayerFormsLost)
	}
	editor := rep.TopPage.(*MemPage)
	if got := editor.Form("body"); got != "未写完的草稿" {
		t.Fatalf("草稿应还原，实为 %q", got)
	}
	home := host.Stack[0].(*MemPage)
	if got := home.ScrollPosition("feed"); got != 320 {
		t.Fatalf("首页滚动应还原为 320，实为 %d", got)
	}
}

func TestRestoreDeduplicatesSameInstance(t *testing.T) {
	reg := newTestRegistry(t)
	s := &Scene{Version: Version, Top: 2, Layers: []Layer{
		{Type: PageDetail, Route: "/item/42", Key: map[string]string{"id": "42"}},
		{Type: PageList, Route: "/list", Key: map[string]string{"tab": "all", "page": "1"}},
		{Type: PageDetail, Route: "/item/42", Key: map[string]string{"id": "42"}},
	}}
	host := &MemHost{}
	rep, err := reg.Restore(s, host)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Built != 2 || rep.Reused != 1 {
		t.Fatalf("同种页面应只重建一份：built=%d reused=%d", rep.Built, rep.Reused)
	}
	// 去重不改变导航栈深度：同一实例按出现位置再次压栈，返回链仍完整。
	if len(host.Stack) != 3 {
		t.Fatalf("栈深应为 3，实为 %d", len(host.Stack))
	}
	if host.Stack[0] != host.Stack[2] {
		t.Fatal("同实例的两层应指向同一个页面对象")
	}
}

func TestDistinctKeySplitsPages(t *testing.T) {
	reg := newTestRegistry(t)
	s := &Scene{Version: Version, Top: 1, Layers: []Layer{
		{Type: PageDetail, Route: "/item/42", Key: map[string]string{"id": "42"}},
		{Type: PageDetail, Route: "/item/43", Key: map[string]string{"id": "43"}},
	}}
	host := &MemHost{}
	rep, err := reg.Restore(s, host)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Built != 2 || rep.Reused != 0 {
		t.Fatalf("关键参数不同应各建一份：built=%d reused=%d", rep.Built, rep.Reused)
	}
}

func TestMissingTypeFallsBackAndBlanks(t *testing.T) {
	reg := newTestRegistry(t)
	s := &Scene{Version: Version, Top: 0, Layers: []Layer{
		{Type: "", Route: "/home"},
	}}
	host := &MemHost{}
	rep, err := reg.Restore(s, host)
	if err == nil || !errors.Is(err, ErrUnsupportedPage) {
		t.Fatalf("缺类型应走 fallback 并报错，实为 %v", err)
	}
	if !rep.White || rep.MissingField(FieldType) != 1 {
		t.Fatalf("应记为白屏且缺类型：white=%v missing=%d", rep.White, rep.MissingField(FieldType))
	}
	if len(host.Blanks) != 1 {
		t.Fatalf("应上报一次白屏，实为 %d", len(host.Blanks))
	}
}

func TestMissingRouteBlanksLayer(t *testing.T) {
	reg := newTestRegistry(t)
	s := &Scene{Version: Version, Top: 0, Layers: []Layer{
		{Type: PageDetail, Route: "", Key: map[string]string{"id": "42"}},
	}}
	host := &MemHost{}
	rep, err := reg.Restore(s, host)
	if err == nil {
		t.Fatal("缺路由应重建失败")
	}
	if !rep.White || rep.BuildFailed != 1 {
		t.Fatalf("white=%v failed=%d", rep.White, rep.BuildFailed)
	}
}

func TestSkipScrollJumpsToTop(t *testing.T) {
	reg := newTestRegistry(t)
	host := &MemHost{}
	rep, err := reg.RestoreWith(sampleScene(), host, []Field{FieldScroll})
	if err != nil {
		t.Fatal(err)
	}
	if rep.LayerJumps != 3 {
		t.Fatalf("三层有滚动，缺字段应全部跳顶：%d", rep.LayerJumps)
	}
	if rep.TopPage == nil || rep.White {
		t.Fatal("缺滚动不应导致白屏：页面仍在，只是停在顶部")
	}
	if rep.TopPage.(*MemPage).ScrollPosition("reviews") != 0 {
		t.Fatal("缺滚动字段应停在顶部")
	}
}

func TestSkipFormLosesDraft(t *testing.T) {
	reg := newTestRegistry(t)
	host := &MemHost{}
	rep, err := reg.RestoreWith(sampleScene(), host, []Field{FieldForm})
	if err != nil {
		t.Fatal(err)
	}
	if rep.LayerFormsLost != 2 {
		t.Fatalf("两层有表单，缺字段应全部丢：%d", rep.LayerFormsLost)
	}
	if got := rep.TopPage.(*MemPage).Form("body"); got != "" {
		t.Fatalf("草稿应丢失，实为 %q", got)
	}
}

func TestSkipKeyMergesDistinctPages(t *testing.T) {
	reg := newTestRegistry(t)
	s := &Scene{Version: Version, Top: 2, Layers: []Layer{
		{Type: PageList, Route: "/list", Key: map[string]string{"tab": "a", "page": "1"}},
		{Type: PageList, Route: "/list", Key: map[string]string{"tab": "a", "page": "2"}},
		{Type: PageList, Route: "/list", Key: map[string]string{"tab": "b", "page": "3"}},
	}}
	host := &MemHost{}
	rep, err := reg.RestoreWith(s, host, []Field{FieldKey})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Reused != 2 || rep.Built != 1 {
		t.Fatalf("缺关键参数会把三层并成一个实例：built=%d reused=%d", rep.Built, rep.Reused)
	}
	if slipped := MergedPairs(s, []Field{FieldKey}, reg); slipped == 0 {
		t.Fatal("应统计到被合并的实例")
	}
}

func TestSkipStackIsEmpty(t *testing.T) {
	reg := newTestRegistry(t)
	host := &MemHost{}
	rep, err := reg.RestoreWith(sampleScene(), host, []Field{FieldStack})
	if !errors.Is(err, ErrEmptyScene) {
		t.Fatalf("缺导航栈应报 ErrEmptyScene，实为 %v", err)
	}
	if !rep.White || len(host.Stack) != 0 {
		t.Fatalf("缺导航栈应白屏且不压栈：white=%v stack=%d", rep.White, len(host.Stack))
	}
}

func TestRestoreRejectsBadSceneWithoutTouchingHost(t *testing.T) {
	reg := newTestRegistry(t)
	host := &MemHost{Stack: []Page{NewMemPage(PageHome, "/home", nil)}}
	s := &Scene{Version: Version, Top: 5, Layers: []Layer{{Type: PageHome, Route: "/home"}}}
	_, err := reg.Restore(s, host)
	if err == nil || !errors.Is(err, ErrBadScene) {
		t.Fatalf("栈顶越界应报 ErrBadScene，实为 %v", err)
	}
}

func TestNilSceneWhites(t *testing.T) {
	reg := newTestRegistry(t)
	rep, err := reg.Restore(nil, &MemHost{})
	if !errors.Is(err, ErrEmptyScene) || !rep.White {
		t.Fatalf("nil 现场应白屏：err=%v white=%v", err, rep.White)
	}
}

func TestRegisterRejectsEmpty(t *testing.T) {
	reg := newTestRegistry(t)
	if err := reg.Register("", func(Shell, Layer) (Page, error) { return nil, nil }); err == nil {
		t.Fatal("空类型应被拒")
	}
	if err := reg.Register(PageHome, nil); err == nil {
		t.Fatal("nil 重建函数应被拒")
	}
}

func TestReverseChromePersisted(t *testing.T) {
	// 端到端：保存 -> JSON -> 读回 -> 逐层还原 -> 逐层返回，顺序应与原来一致。
	reg := newTestRegistry(t)
	s := sampleScene()
	raw, err := Encode(s)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	host := &MemHost{}
	if _, err := reg.Restore(got, host); err != nil {
		t.Fatal(err)
	}
	var order []string
	for {
		p, ok := host.Back()
		if !ok {
			break
		}
		order = append(order, p.Type()+":"+p.Route())
	}
	want := []string{"editor:/editor/draft1", "detail:/item/42", "list:/list", "home:/home"}
	if len(order) != len(want) {
		t.Fatalf("返回层数不对：%v", order)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("返回顺序不对：got=%v want=%v", order, want)
		}
	}
}
