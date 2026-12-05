package deeplink

import (
	"errors"
	"net/url"
	"reflect"
	"testing"

	"gomobile/internal/model"
)

// 商品推送反例的标准装配：App 路由在网页侧有同路径表项，商店地址兜底。
func productBuilder(t *testing.T) *ChainBuilder {
	t.Helper()
	b, err := NewChainBuilder(ChainConfig{
		WebOrigin: "https://shop.example.com",
		Routes: map[string]string{
			"/item/42":  "",
			"/help/faq": "/help/faq",
		},
		StoreURL: "https://apps.apple.com/cn/app/id123456789",
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestChainThreeLayersOrderedAppWebStore(t *testing.T) {
	l, err := Parse("app://shop/item/42?from=push")
	if err != nil {
		t.Fatal(err)
	}
	if l.Raw != "app://shop/item/42?from=push" {
		t.Fatalf("Raw 应保留原始文本，得到 %q", l.Raw)
	}

	ch := productBuilder(t).Build(l)
	if ch.Len() != 3 {
		t.Fatalf("全载体可用时应为三层，实为 %d（%+v）", ch.Len(), ch.Hops)
	}
	wantCarriers := []Carrier{CarrierApp, CarrierWeb, CarrierStore}
	if got := ch.Carriers(); !reflect.DeepEqual(got, wantCarriers) {
		t.Fatalf("载体顺序应为 应用→网页→商店，得到 %v", got)
	}
	if !reflect.DeepEqual([]Carrier(ch.Priority), wantCarriers) {
		t.Fatalf("优先级集合应为 %v，得到 %v", wantCarriers, ch.Priority)
	}
	if ch.Priority.Len() != ch.Len() {
		t.Fatal("优先级集合大小必须等于链层数（可回退载体数）")
	}

	// 第 0 层：应用，原始深链原样。
	appHop, ok := ch.First()
	if !ok || appHop.Carrier != CarrierApp || appHop.Priority != 0 {
		t.Fatalf("首跳应为应用层 priority=0：%+v ok=%v", appHop, ok)
	}
	if appHop.URL != l.Raw || !appHop.SamePath || appHop.Path != "/item/42" {
		t.Fatalf("应用层应保留原始深链与目标路径：%+v", appHop)
	}

	// 第 1 层：网页，必须是同路径地址且带上参数，绝不是首页。
	webHop, ok := ch.Hop(CarrierWeb)
	if !ok {
		t.Fatal("应包含网页层")
	}
	if webHop.Priority != 1 || webHop.Path != "/item/42" || !webHop.SamePath {
		t.Fatalf("网页层应为同路径且 priority=1：%+v", webHop)
	}
	u, err := url.Parse(webHop.URL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme != "https" || u.Host != "shop.example.com" || u.Path != "/item/42" {
		t.Fatalf("网页回退必须落到同一商品路径，得到 %s", webHop.URL)
	}
	if u.Path == "/" {
		t.Fatal("回退地址不得是首页")
	}
	if u.Query().Get("from") != "push" {
		t.Fatalf("网页层应保留来源参数：%s", u.RawQuery)
	}

	// 第 2 层：商店，地址原样。
	storeHop, ok := ch.Hop(CarrierStore)
	if !ok || storeHop.Priority != 2 {
		t.Fatalf("应包含商店层且 priority=2：%+v ok=%v", storeHop, ok)
	}
	if storeHop.URL != "https://apps.apple.com/cn/app/id123456789" {
		t.Fatalf("商店地址不对：%s", storeHop.URL)
	}

	urls := ch.URLs()
	if len(urls) != 3 || urls[0] != l.Raw || urls[1] != webHop.URL || urls[2] != storeHop.URL {
		t.Fatalf("URLs 顺序应与链一致：%v", urls)
	}
}

// TestProductLinkNeverHomepage 复现 prompt 的反例：商品链接在 App 未装时，
// 网页回退必须到 /item/42，而不是 https://shop.example.com/。
func TestProductLinkNeverHomepage(t *testing.T) {
	l, _ := Parse("app://shop/item/42")
	ch := productBuilder(t).Build(l)
	web, ok := ch.Hop(CarrierWeb)
	if !ok {
		t.Fatal("应有网页层")
	}
	u, _ := url.Parse(web.URL)
	if u.Path != "/item/42" {
		t.Fatalf("商品深链回退到了 %q，用户找不到商品", u.Path)
	}
}

// TestChainWithoutWebRouteSkipsWebToStore 路由表未登记的目标没有同路径网页，
// 网页载体不可用：优先级集合收缩为 [应用, 商店]，而不是用首页凑一层。
func TestChainWithoutWebRouteSkipsWebToStore(t *testing.T) {
	b, err := NewChainBuilder(ChainConfig{
		WebOrigin: "https://shop.example.com",
		Routes:    map[string]string{"/help/faq": ""},
		StoreURL:  "https://play.google.com/store/apps/details?id=com.example",
	})
	if err != nil {
		t.Fatal(err)
	}
	l, _ := Parse("app://shop/order/99")
	ch := b.Build(l)

	if ch.Len() != 2 {
		t.Fatalf("无同路径网页时应为两层，实为 %d：%+v", ch.Len(), ch.Hops)
	}
	if got := ch.Carriers(); !reflect.DeepEqual(got, []Carrier{CarrierApp, CarrierStore}) {
		t.Fatalf("可用载体集合应为 [app store]，得到 %v", got)
	}
	if _, ok := ch.Hop(CarrierWeb); ok {
		t.Fatal("路由未命中时不应出现网页层")
	}
	store, _ := ch.Hop(CarrierStore)
	if store.URL != "https://play.google.com/store/apps/details?id=com.example" {
		t.Fatalf("应落到商店：%s", store.URL)
	}
}

// TestChainAppOnly 没有路由表也没有商店地址时，集合只剩应用载体本身。
func TestChainAppOnly(t *testing.T) {
	b, err := NewChainBuilder(ChainConfig{})
	if err != nil {
		t.Fatal(err)
	}
	l, _ := Parse("app://shop/item/42")
	ch := b.Build(l)
	if ch.Len() != 1 || !ch.Priority.Contains(CarrierApp) || ch.Priority.Contains(CarrierWeb) || ch.Priority.Contains(CarrierStore) {
		t.Fatalf("空配置应只有应用层：%+v", ch)
	}
	if first, ok := ch.First(); !ok || first.URL != "app://shop/item/42" {
		t.Fatalf("应用层地址不对：%+v ok=%v", first, ok)
	}
}

// TestBuildChainConvenience 验证一键封装与配置错误透传。
func TestBuildChainConvenience(t *testing.T) {
	l, _ := Parse("app://shop/help/faq")
	ch, err := BuildChain(l, ChainConfig{
		WebOrigin: "https://shop.example.com",
		Routes:    map[string]string{"/help/faq": ""},
	})
	if err != nil {
		t.Fatal(err)
	}
	if ch.Len() != 2 || !ch.Priority.Contains(CarrierWeb) {
		t.Fatalf("便捷封装链不对：%+v", ch)
	}

	if _, err := BuildChain(l, ChainConfig{StoreURL: "not-an-url"}); !errors.Is(err, model.ErrBadOption) {
		t.Fatalf("非法商店地址应包装 ErrBadOption，得到 %v", err)
	}
}

func TestNewChainBuilderAcceptsMarketScheme(t *testing.T) {
	// Android 市场链接是 market:// 而非 https，只要是绝对 URL 就应接受。
	if _, err := NewChainBuilder(ChainConfig{StoreURL: "market://details?id=com.example"}); err != nil {
		t.Fatalf("market scheme 商店地址应合法：%v", err)
	}
}

func TestSelectPriorityDedupAndOrder(t *testing.T) {
	// 乱序 + 重复传入，结果仍按 应用>网页>商店 去重排序。
	got := SelectPriority(CarrierStore, CarrierApp, CarrierWeb, CarrierApp)
	want := PrioritySet{CarrierApp, CarrierWeb, CarrierStore}
	if !reflect.DeepEqual(got, want) || got.Len() != 3 {
		t.Fatalf("SelectPriority = %v (len=%d), want %v", got, got.Len(), want)
	}
	if got := SelectPriority(CarrierStore); !reflect.DeepEqual(got, PrioritySet{CarrierStore}) {
		t.Fatalf("仅商店可用时集合应为 [store]，得到 %v", got)
	}
	if got := SelectPriority(); got.Len() != 0 {
		t.Fatalf("无可用载体时集合应为空，得到 %v", got)
	}
}

func TestCarrierLabelsAndRank(t *testing.T) {
	cases := map[Carrier]string{CarrierApp: "应用", CarrierWeb: "网页", CarrierStore: "商店"}
	for c, want := range cases {
		if c.Label() != want || c.String() != string(c) {
			t.Fatalf("载体 %v 的标签/标识不对：label=%q string=%q", c, c.Label(), c.String())
		}
	}
	if CarrierApp.Rank() >= CarrierWeb.Rank() || CarrierWeb.Rank() >= CarrierStore.Rank() {
		t.Fatal("优先级次序应为 app < web < store")
	}
}

func TestBuildNilSafety(t *testing.T) {
	var b *ChainBuilder
	if b.Build(nil) != nil {
		t.Fatal("nil builder/nil link 应返回 nil 链")
	}
	var ch *Chain
	if ch.Len() != 0 || ch.Carriers() != nil || len(ch.URLs()) != 0 {
		t.Fatal("nil Chain 的只读方法应安全返回零值")
	}
	if _, ok := ch.First(); ok {
		t.Fatal("nil Chain 不应有首跳")
	}
}

// TestChainConsistencyDrivesFidelity 把“保真度=路径一致率”落到链层面：
// 同一批深链经构建器后，网页层 SamePath 的比例应等于路由表一致率。
func TestChainConsistencyDrivesFidelity(t *testing.T) {
	b, err := NewChainBuilder(ChainConfig{
		WebOrigin: "https://shop.example.com",
		Routes: map[string]string{
			"/item/42": "",             // 同路径，保真
			"/help":    "/help-center", // 有网页页但路径不一致，保真度打折
		},
		StoreURL: "https://store.example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	paths := []string{"/item/42", "/help", "/order/1"}
	consistentWeb := 0
	webLayers := 0
	for _, p := range paths {
		l, perr := Parse("app://shop" + p)
		if perr != nil {
			t.Fatal(perr)
		}
		ch := b.Build(l)
		if h, ok := ch.Hop(CarrierWeb); ok {
			webLayers++
			if h.SamePath {
				consistentWeb++
			}
		}
	}
	if webLayers != 2 {
		t.Fatalf("两条路径有网页路由，网页层应为 2，实为 %d", webLayers)
	}
	if consistentWeb != 1 {
		t.Fatalf("仅同路径映射的一条应判为保真，实为 %d", consistentWeb)
	}
	rate := b.RouteTable().ConsistencyRate(paths)
	if rate != 1.0/3.0 {
		t.Fatalf("路径一致率应为 1/3（回退保真度），实为 %v", rate)
	}
}
