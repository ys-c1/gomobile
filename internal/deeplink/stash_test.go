package deeplink

import (
	"testing"
	"time"

	"gomobile/internal/model"
)

var baseTime = time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)

func TestClassifierByNameAndValue(t *testing.T) {
	c := NewClassifier(nil)
	cases := []struct {
		key, val string
		want     Sensitivity
	}{
		{"from", "push", Insensitive},
		{"phone", "13800138000", Sensitive},     // 参数名命中
		{"mobile_no", "x", Sensitive},           // 子串命中
		{"addr", "北京市海淀区", Sensitive},           // 地址
		{"lat", "31.2", Sensitive},              // 定位
		{"contact", "13800138000", Sensitive},   // 参数名不命中，值是手机号
		{"contact", "138-0013-8000", Sensitive}, // 带连字符的手机号
		{"contact", "not-a-phone", Insensitive}, // 值也不命中
		{"id", "12345", Insensitive},            // 短数字不是手机号
	}
	for _, tc := range cases {
		if got := c.Classify(tc.key, tc.val); got != tc.want {
			t.Errorf("Classify(%q,%q)=%s，want %s", tc.key, tc.val, got, tc.want)
		}
	}
}

func TestClassifierSplit(t *testing.T) {
	c := NewClassifier(nil)
	in, sen := c.Split(map[string]string{
		"from":  "push",
		"phone": "13800138000",
		"addr":  "海淀区",
	})
	if len(in) != 1 || in["from"] != "push" {
		t.Fatalf("不敏感切分不对：%v", in)
	}
	if len(sen) != 2 {
		t.Fatalf("敏感切分不对：%v", sen)
	}
}

func TestRetentionFeasible(t *testing.T) {
	p, err := NewRetentionPolicy(2*time.Minute, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Feasible() {
		t.Fatal("2m<=10m 区间应非空")
	}
	if p.SensitiveTTL() != 10*time.Minute {
		t.Fatalf("敏感 TTL 应取隐私上界，实为 %v", p.SensitiveTTL())
	}
	if p.PlainTTL() != 2*time.Minute {
		t.Fatalf("普通 TTL 应取最短留存，实为 %v", p.PlainTTL())
	}

	bad, err := NewRetentionPolicy(30*time.Minute, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if bad.Feasible() {
		t.Fatal("30m>5m 区间应为空")
	}
	if bad.SensitiveTTL() != 0 {
		t.Fatalf("区间为空时敏感 TTL 应为 0，实为 %v", bad.SensitiveTTL())
	}

	if _, err := NewRetentionPolicy(0, time.Minute); err == nil {
		t.Fatal("非正约束应报错")
	}
}

// 可行区间非空：敏感字段落盘，回跳直接还原，无需重新拉取。
func TestStoreFeasibleRoundTrip(t *testing.T) {
	p, _ := NewRetentionPolicy(2*time.Minute, 10*time.Minute)
	st, err := NewStore(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	l, _ := Parse("app://shop/item/42?from=push&phone=13800138000&addr=海淀区")
	e := st.Stash(l, baseTime)

	if e.HasSensitive() != true || e.NeedsRefetch() {
		t.Fatalf("可行时敏感字段应落盘且不需重拉：%+v", e)
	}
	if e.Sensitive["phone"] != "13800138000" || e.Sensitive["addr"] != "海淀区" {
		t.Fatalf("敏感字段存错：%v", e.Sensitive)
	}
	if e.Insensitive["from"] != "push" {
		t.Fatalf("不敏感字段存错：%v", e.Insensitive)
	}

	got, ok := st.Take(e.ID, baseTime.Add(90*time.Second))
	if !ok {
		t.Fatal("TTL 内应可取回")
	}
	restored, err := st.Restore(got, nil)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Params["phone"] != "13800138000" ||
		restored.Params["addr"] != "海淀区" ||
		restored.Params["from"] != "push" ||
		restored.Path != "/item/42" {
		t.Fatalf("还原不对：%+v", restored.Params)
	}
	if restored.Fallback != "https://shop/item/42" {
		t.Fatalf("回退地址不对：%s", restored.Fallback)
	}
}

// 区间为空：只存路径与不敏感参数，敏感键转 RefetchKeys，回跳后重新拉取。
func TestStoreInfeasibleDegrades(t *testing.T) {
	p, _ := NewRetentionPolicy(30*time.Minute, 5*time.Minute)
	st, _ := NewStore(p, nil)
	l, _ := Parse("app://order/confirm?from=push&phone=13800138000&addr=海淀区")
	e := st.Stash(l, baseTime)

	if e.HasSensitive() {
		t.Fatal("区间为空时敏感字段不应落盘")
	}
	if !e.NeedsRefetch() || len(e.RefetchKeys) != 2 {
		t.Fatalf("应记录两个待重拉键：%v", e.RefetchKeys)
	}
	if e.Insensitive["from"] != "push" || e.Path != "/confirm" {
		t.Fatal("路径与不敏感参数仍应暂存")
	}

	got, ok := st.Take(e.ID, baseTime.Add(time.Minute))
	if !ok {
		t.Fatal("降级条目在普通 TTL 内应可取回")
	}

	// 不补齐敏感参数应报错，并列出缺失键。
	if _, err := st.Restore(got, map[string]string{}); err == nil {
		t.Fatal("缺敏感参数时还原应报错")
	} else if miss := got.Missing(map[string]string{}); len(miss) != 2 {
		t.Fatalf("缺失键应为 2 个：%v %v", miss, err)
	}

	// 注入未声明的键应被拒。
	if _, err := st.Restore(got, map[string]string{
		"phone": "13800138000", "addr": "海淀区", "evil": "x",
	}); err == nil {
		t.Fatal("未声明参数应拒绝")
	}

	restored, err := st.Restore(got, map[string]string{
		"phone": "13800138000", "addr": "海淀区",
	})
	if err != nil {
		t.Fatal(err)
	}
	if restored.Params["phone"] != "13800138000" ||
		restored.Params["addr"] != "海淀区" ||
		restored.Params["from"] != "push" {
		t.Fatalf("重拉后还原不对：%v", restored.Params)
	}
}

// 敏感字段先到隐私上界：普通部分仍可回跳，敏感部分转重新拉取。
func TestStoreSensitiveExpiresFirst(t *testing.T) {
	// 普通 TTL 30m（最短留存），敏感 TTL 10m（隐私上界），两者错开。
	long, _ := NewRetentionPolicy(30*time.Minute, 10*time.Minute)
	st, _ := NewStore(long, nil)
	l, _ := Parse("app://shop/item/42?from=push&phone=13800138000")
	e := st.Stash(l, baseTime)

	got, ok := st.Take(e.ID, baseTime.Add(15*time.Minute))
	if !ok {
		t.Fatal("普通 TTL 30m 未到，条目应仍可取回")
	}
	if got.HasSensitive() {
		t.Fatal("超过隐私上界后敏感字段应已作废")
	}
	if !got.NeedsRefetch() || len(got.RefetchKeys) != 1 || got.RefetchKeys[0] != "phone" {
		t.Fatalf("phone 应转入重拉：%v", got.RefetchKeys)
	}
	if got.Insensitive["from"] != "push" {
		t.Fatal("不敏感参数应仍在")
	}

	// 普通 TTL 也过了之后，整条暂存失效。
	st2, _ := NewStore(long, nil)
	e2 := st2.Stash(l, baseTime)
	if _, ok := st2.Take(e2.ID, baseTime.Add(31*time.Minute)); ok {
		t.Fatal("超过普通 TTL 的条目应取不到")
	}
}

func TestStoreGCAndSingleUse(t *testing.T) {
	p, _ := NewRetentionPolicy(time.Minute, 5*time.Minute)
	st, _ := NewStore(p, nil)
	l, _ := Parse("app://shop/item/1?from=a")
	e := st.Stash(l, baseTime)
	if st.Len() != 1 {
		t.Fatalf("暂存数应为 1，实为 %d", st.Len())
	}
	if _, ok := st.Take(e.ID, baseTime); !ok {
		t.Fatal("首次取回应成功")
	}
	if _, ok := st.Take(e.ID, baseTime); ok {
		t.Fatal("暂存应一次性，二次取回失败")
	}

	e2 := st.Stash(l, baseTime)
	if n := st.GC(baseTime.Add(2 * time.Minute)); n != 1 {
		t.Fatalf("GC 应清 1 条过期，实为 %d", n)
	}
	if _, ok := st.Take(e2.ID, baseTime.Add(2*time.Minute)); ok {
		t.Fatal("GC 后不应再取回")
	}
}

func TestStoreRejectsBadPolicy(t *testing.T) {
	if _, err := NewStore(RetentionPolicy{MinRetention: 0, PrivacyMax: time.Minute}, nil); err == nil {
		t.Fatal("非正约束应报错")
	}
}

func TestDiagnoseThreeBranches(t *testing.T) {
	whitelist := []string{"/help"}

	login, _ := Parse("app://shop/help/faq")
	if got := login.Diagnose(false, whitelist, false); got != LandingNotLogin {
		t.Fatalf("白名单内未登录应为 not_login，实为 %s", got)
	}

	out, _ := Parse("app://order/confirm")
	if got := out.Diagnose(false, whitelist, false); got != LandingOutsideWhitelist {
		t.Fatalf("白名单外未登录应为 outside_whitelist，实为 %s", got)
	}

	lost, _ := Parse("app://order/confirm?id=9")
	if got := lost.Diagnose(true, whitelist, true); got != LandingParamLost {
		t.Fatalf("回跳只带首页应为 param_lost，实为 %s", got)
	}
	// 回跳丢参与登录态无关：未登录但回跳丢参仍归此支。
	if got := lost.Diagnose(false, whitelist, true); got != LandingParamLost {
		t.Fatalf("回跳丢参应独立成支，实为 %s", got)
	}

	ok, _ := Parse("app://help/faq")
	if got := ok.Diagnose(true, whitelist, false); got != LandingNone {
		t.Fatalf("已登录且回跳完整应为 none，实为 %s", got)
	}
}

// 复现“最近二十次投诉、回跳丢参占一半”的统计。
func TestTallyTwentyComplaints(t *testing.T) {
	landings := make([]Landing, 20)
	for i := range landings {
		switch {
		case i < 10:
			landings[i] = LandingParamLost
		case i < 15:
			landings[i] = LandingNotLogin
		default:
			landings[i] = LandingOutsideWhitelist
		}
	}
	m := Tally(landings)
	if m[LandingParamLost] != 10 || m[LandingNotLogin] != 5 || m[LandingOutsideWhitelist] != 5 {
		t.Fatalf("统计不对：%v", m)
	}
	if got := m[LandingParamLost]; got*2 != len(landings) {
		t.Fatalf("回跳丢参应占一半：%d/20", got)
	}
}

// 端到端：深链 -> 登录回跳（只带首页）-> 暂存救回 -> 还原目标页。
func TestEndToEndRescueAfterHomeRedirect(t *testing.T) {
	p, _ := NewRetentionPolicy(2*time.Minute, 10*time.Minute)
	st, _ := NewStore(p, NewClassifier(nil))

	raw := "app://order/confirm?from=push&phone=13800138000&addr=海淀区"
	l, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	// 用户点开时未登录、白名单外，但回跳链路会丢参——暂存先救下来。
	if l.Diagnose(false, []string{"/help"}, true) != LandingParamLost {
		t.Fatal("应归为回跳丢参")
	}
	e := st.Stash(l, baseTime)

	// 登录页回跳只给首页地址，参数全丢；靠暂存 ID 取回。
	got, ok := st.Take(e.ID, baseTime.Add(90*time.Second))
	if !ok {
		t.Fatal("登录回跳窗口内应可取回暂存")
	}
	restored, err := st.Restore(got, nil)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Host != "order" || restored.Path != "/confirm" {
		t.Fatalf("目标页救回不对：%+v", restored)
	}
	if restored.Params["phone"] != "13800138000" {
		t.Fatal("敏感参数应随暂存还原")
	}
	_ = model.ErrBadOption
}
