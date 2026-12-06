package scene

import (
	"encoding/json"
	"errors"
	"testing"
)

func sampleScene() *Scene {
	return &Scene{
		Version:   Version,
		SavedAtMS: 1765000000000,
		Top:       3,
		Layers: []Layer{
			{Type: PageHome, Route: "/home", Scroll: map[string]int{"feed": 320},
				Form: map[string]string{"search": "鞋"}},
			{Type: PageList, Route: "/list", Key: map[string]string{"tab": "all", "page": "2"},
				Scroll: map[string]int{"grid": 1400}},
			{Type: PageDetail, Route: "/item/42", Key: map[string]string{"id": "42"},
				Scroll: map[string]int{"reviews": 2100}},
			{Type: PageEditor, Route: "/editor/draft1", Key: map[string]string{"draftId": "draft1"},
				Form: map[string]string{"body": "未写完的草稿", "title": "订单备注"}},
		},
	}
}

func newTestRegistry(t *testing.T) *Registry {
	t.Helper()
	r, err := NewRegistry(DemoRules(), func(shell Shell, l Layer) (Page, error) {
		return nil, ErrUnsupportedPage
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, typ := range []string{PageHome, PageList, PageDetail, PageEditor, PageProfile} {
		typ := typ
		r.Register(typ, func(shell Shell, l Layer) (Page, error) {
			if l.Route == "" {
				return nil, ErrUnsupportedPage
			}
			p := NewMemPage(typ, l.Route, l.Key)
			for k, v := range l.Form {
				p.SetForm(k, v)
			}
			return p, nil
		})
	}
	return r
}

func TestRoundTripKeepsAllFields(t *testing.T) {
	s := sampleScene()
	raw, err := Encode(s)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.Depth() != 4 || got.Top != 3 {
		t.Fatalf("栈深/栈顶不对：depth=%d top=%d", got.Depth(), got.Top)
	}
	if got.Layers[1].Key["page"] != "2" || got.Layers[2].Scroll["reviews"] != 2100 {
		t.Fatalf("字段丢失：%+v", got.Layers)
	}
	// 深拷贝隔离：改副本不影响原现场。
	cp := got.Clone()
	cp.Layers[0].Key = map[string]string{"x": "y"}
	if s.Layers[0].Key != nil {
		t.Fatal("Clone 应深拷贝")
	}
}

func TestEncodeRejectsBadScene(t *testing.T) {
	cases := []*Scene{
		nil,
		{Version: Version},
		{Version: Version, Top: 2, Layers: []Layer{{Type: PageHome, Route: "/home"}}},
		{Version: Version, Top: 0, Layers: []Layer{{Type: PageHome, Route: "/home",
			Scroll: map[string]int{"feed": -1}}}},
		{Version: Version, Top: 0, Layers: []Layer{{Type: PageHome, Route: "/home",
			Scroll: map[string]int{"": 1}}}},
	}
	for i, s := range cases {
		if _, err := Encode(s); err == nil {
			t.Fatalf("case %d 应报错", i)
		}
	}
}

func TestDecodeRejectsVersionMismatch(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{"version": 99, "top": 0,
		"layers": []Layer{{Type: PageHome, Route: "/home"}}})
	if _, err := Decode(raw); !errors.Is(err, ErrVersion) {
		t.Fatalf("版本不符应报 ErrVersion，实为 %v", err)
	}
}

func TestDecodeRejectsCorrupt(t *testing.T) {
	if _, err := Decode([]byte("{")); err == nil || !errors.Is(err, ErrBadScene) {
		t.Fatalf("坏 JSON 应报 ErrBadScene，实为 %v", err)
	}
}

func TestStripIsDeepAndNonMutating(t *testing.T) {
	s := sampleScene()
	cp := Strip(s, FieldKey, FieldForm)
	if len(cp.Layers[1].Key) != 0 || len(cp.Layers[3].Form) != 0 {
		t.Fatalf("字段应被去掉：%+v", cp.Layers)
	}
	if s.Layers[1].Key["page"] != "2" || s.Layers[3].Form["body"] != "未写完的草稿" {
		t.Fatal("Strip 不应修改原现场")
	}
	if got := Strip(s, FieldStack); got.Depth() != 0 {
		t.Fatal("去掉导航栈应得到空栈")
	}
}

func TestFieldsAndLabels(t *testing.T) {
	fs := Fields()
	if len(fs) != 6 {
		t.Fatalf("字段数应为 6，实为 %d", len(fs))
	}
	for _, f := range fs {
		if f.Label() == "" || f.Label() == string(f) {
			t.Fatalf("字段 %q 缺少中文标签", f)
		}
	}
}

func TestRulesValidate(t *testing.T) {
	bad := []Rules{
		{},
		{Types: map[string]string{"/home": PageHome}},
		{DefaultType: PageHome},
		{Types: map[string]string{"": PageHome}, DefaultKeyParams: []string{"id"}},
		{Types: map[string]string{"/home": ""}, DefaultKeyParams: []string{"id"}},
		{Types: map[string]string{"/home": PageHome}, KeyParams: map[string][]string{PageHome: {""}}},
		{Types: map[string]string{"/home": PageHome}, DefaultKeyParams: []string{""}},
		{Types: map[string]string{"/home": PageHome}, KeyParams: map[string][]string{"": {"id"}}},
	}
	for i, r := range bad {
		if err := r.Validate(); err == nil || !errors.Is(err, ErrBadScene) {
			t.Fatalf("case %d 应被拒，实为 %v", i, err)
		}
	}
	if err := DemoRules().Validate(); err != nil {
		t.Fatalf("示例规则应合法：%v", err)
	}
}

func TestTypeOfLongestPrefix(t *testing.T) {
	r := DemoRules()
	// /order/ 与 /item/ 都映射到 detail；/home 走精确前缀。
	if got := r.TypeOf("/order/70"); got != PageDetail {
		t.Fatalf("/order/70 应为 detail，实为 %s", got)
	}
	if got := r.TypeOf("/unknown"); got != PageHome {
		t.Fatalf("未匹配路由应回落默认类型，实为 %s", got)
	}
}
