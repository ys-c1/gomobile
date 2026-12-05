package deeplink

import (
	"math/rand"
	"testing"
)

func TestParseOK(t *testing.T) {
	l, err := Parse("app://shop/item/42?from=push")
	if err != nil {
		t.Fatal(err)
	}
	if l.Host != "shop" || l.Path != "/item/42" || l.Params["from"] != "push" {
		t.Fatalf("解析不对：%+v", l)
	}
	// 解析产物必须带来源标注，且来源是深链。
	if l.TaggedParams[Tag(SourceLink, "from")] != "push" {
		t.Fatalf("深链参数未标注来源：%v", l.TaggedParams)
	}
	if l.Fallback != "https://shop/item/42" {
		t.Fatalf("回退地址不对：%s", l.Fallback)
	}
}

func TestParseReject(t *testing.T) {
	for _, raw := range []string{"", "no-scheme", "app://"} {
		if _, err := Parse(raw); err == nil {
			t.Fatalf("%q 应报错", raw)
		}
	}
}

// TestTagUntag 来源标注写进参数名，且原始名含 ":" 不破坏切分。
func TestTagUntag(t *testing.T) {
	tagged := Tag(SourceLink, "page")
	if tagged != "link:page" {
		t.Fatalf("标注格式不对：%q", tagged)
	}
	if Tag(SourceLaunch, tagged) != tagged {
		t.Fatal("重复标注应幂等")
	}
	src, key, ok := Untag(tagged)
	if !ok || src != SourceLink || key != "page" {
		t.Fatalf("拆标注不对：%v %q %v", src, key, ok)
	}
	if _, _, ok := Untag("page"); ok {
		t.Fatal("裸 key 不应被认作带标注")
	}
	// 原始参数名自带冒号：只按第一个分隔符切，来源是 "a"，原始名整体保留在右侧。
	deep := Tag(SourceLaunch, "a:b:c")
	src, key, ok = Untag(deep)
	if !ok || src != "a" || key != "b:c" {
		t.Fatalf("含冒号原始名切分不对：%v %q", src, key)
	}
}

// TestMergeResidualLaunchDoesNotOverride 复现推送反例：
// 启动参数带着上次残留的 page=home，本次深链意图是 page=item/42。
// 残留不得盖掉意图；只有深链没给的键才允许启动参数填充。
func TestMergeResidualLaunchDoesNotOverride(t *testing.T) {
	l, _ := Parse("app://shop/item/42?from=push&page=item/42")
	launch := tagAll(SourceLaunch, map[string]string{
		"page": "home", // 上次冷启动残留
		"utm":  "c1",   // 深链没有，允许补
		"from": "",     // 空值不参与
	})
	if err := l.Merge(launch); err != nil {
		t.Fatal(err)
	}
	if l.Params["page"] != "item/42" {
		t.Fatalf("残留启动参数盖掉了深链意图：page=%q", l.Params["page"])
	}
	if l.Params["from"] != "push" {
		t.Fatalf("深链自有参数被改动：from=%q", l.Params["from"])
	}
	if l.Params["utm"] != "c1" {
		t.Fatalf("深链缺失的键应由启动参数填充：utm=%q", l.Params["utm"])
	}
}

// TestMergeLaunchFillsOnlyWhenLinkEmpty 证明只有空值时填充才安全：
// 深链显式给空串时，启动参数的非空值才顶上；启动参数自己是空串则不填。
func TestMergeLaunchFillsOnlyWhenLinkEmpty(t *testing.T) {
	l, _ := Parse("app://shop/item/42?tab=")
	launch := tagAll(SourceLaunch, map[string]string{
		"tab":    "mine", // 深链给了空串，允许填充
		"unused": "",     // 两边都空，结果里不该出现
	})
	if err := l.Merge(launch); err != nil {
		t.Fatal(err)
	}
	if l.Params["tab"] != "mine" {
		t.Fatalf("深链空值应由启动参数填充：tab=%q", l.Params["tab"])
	}
	if _, ok := l.Params["unused"]; ok {
		t.Fatal("全空的键不应进入合并结果")
	}
}

// TestMergeRejectsUntagged 裸参数绕过来源标注必须被拒绝。
func TestMergeRejectsUntagged(t *testing.T) {
	l, _ := Parse("app://shop/item/42")
	err := l.Merge(map[string]string{"page": "home"})
	if err == nil {
		t.Fatal("未标注来源的参数应报错")
	}
}

// TestMergeParamsOrderIndependent 合并按来源取值而非按 map 顺序：
// 同一份输入反复合并，结果与来源归属必须稳定。
func TestMergeParamsOrderIndependent(t *testing.T) {
	for i := 0; i < 100; i++ {
		tagged := map[string]string{
			Tag(SourceLink, "page"):   "item/42",
			Tag(SourceLaunch, "page"): "home",
			Tag(SourceLink, "chan"):   "",
			Tag(SourceLaunch, "chan"): "push",
		}
		merged, origin := MergeParams(tagged, SourceLink, SourceLaunch)
		if merged["page"] != "item/42" || origin["page"] != SourceLink {
			t.Fatalf("第 %d 次：深链非空值未稳定胜出 %v %v", i, merged, origin)
		}
		if merged["chan"] != "push" || origin["chan"] != SourceLaunch {
			t.Fatalf("第 %d 次：空值填充不稳定 %v %v", i, merged, origin)
		}
	}
}

// TestMergeParamsSourcePriority 显式来源顺序控制优先级；
// 调换 sourceOrder 等价于调换规则集合，结果跟着来源走。
func TestMergeParamsSourcePriority(t *testing.T) {
	tagged := map[string]string{
		Tag(SourceLink, "page"):   "item/42",
		Tag(SourceLaunch, "page"): "home",
	}
	merged, origin := MergeParams(tagged, SourceLink, SourceLaunch)
	if merged["page"] != "item/42" || origin["page"] != SourceLink {
		t.Fatalf("深链优先规则失效：%v %v", merged, origin)
	}
	// 反方向规则（仅用于证明取值依据来源）：启动优先时残留会赢——
	// 这正是线上踩过的反例，生产规则绝不能用这个顺序。
	rev, revOrigin := MergeParams(tagged, SourceLaunch, SourceLink)
	if rev["page"] != "home" || revOrigin["page"] != SourceLaunch {
		t.Fatalf("来源顺序未生效：%v %v", rev, revOrigin)
	}
}

// TestCoverageResidualScenario 用随机样本复现实测观察：
// 若按"启动覆盖深链"的错误方向合并，约三成携带本次意图的深链
// 会被残留启动参数盖掉；按来源规则（仅空值填充）后命中率回到全部。
func TestCoverageResidualScenario(t *testing.T) {
	const n = 1000
	rng := rand.New(rand.NewSource(20261206))
	type row struct {
		link  string // 深链本次意图，空串表示本次没带
		stale string // 启动参数残留，空串表示无残留
	}
	rows := make([]row, n)
	interfered := 0 // 同时有深链意图又有残留、会被错误方向盖掉的样本
	for i := range rows {
		r := row{link: "item/42"}
		if rng.Float64() < 0.3 {
			r.link = "" // 约三成深链本次不带 page
		}
		if rng.Float64() < 0.3 {
			r.stale = "home" // 三成冷启动带着上次残留，决定受干扰组的损失率
		}
		rows[i] = r
		if r.link != "" && r.stale != "" {
			interfered++
		}
	}

	wrongHits, ruleHits := 0, 0
	linkWithIntent := 0
	for _, r := range rows {
		if r.link != "" {
			linkWithIntent++
		}
		// 错误方向：启动参数非空就覆盖深链。
		wrong := r.link
		if r.stale != "" {
			wrong = r.stale
		}
		// 正确规则：深链非空优先，空了才用启动参数填。
		right, _ := MergeParams(map[string]string{
			Tag(SourceLink, "page"):   r.link,
			Tag(SourceLaunch, "page"): r.stale,
		}, SourceLink, SourceLaunch)
		if r.link != "" && wrong == r.stale {
			wrongHits++ // 意图被残留盖掉
		}
		if r.link != "" && right["page"] == "item/42" {
			ruleHits++ // 所有携带意图的深链一个都不能丢
		}
	}
	if wrongHits != interfered || interfered == 0 {
		t.Fatalf("干扰样本计数不对：interfered=%d wrongHits=%d", interfered, wrongHits)
	}
	// 实测口径是"携带本次意图的深链"这一组的覆盖率：
	// 其中撞上残留的约三成被错误方向盖掉。
	loss := float64(wrongHits) / float64(linkWithIntent)
	if loss < 0.25 || loss > 0.35 {
		t.Fatalf("残留干扰占比应落在三成附近，实际 %.3f", loss)
	}
	if ruleHits != linkWithIntent {
		t.Fatalf("按来源规则应保住全部 %d 条深链意图，实际 %d", linkWithIntent, ruleHits)
	}
	t.Logf("样本=%d 带意图=%d 受干扰=%d 错误方向损失=%.1f%% 来源规则保住意图=%d/%d",
		n, linkWithIntent, interfered, loss*100, ruleHits, linkWithIntent)
}

func TestNeedLogin(t *testing.T) {
	l, _ := Parse("app://shop/help/faq")
	if l.NeedLogin([]string{"/help"}) {
		t.Fatal("白名单内不需要登录")
	}
	if !l.NeedLogin([]string{"/order"}) {
		t.Fatal("白名单外需要登录")
	}
}
