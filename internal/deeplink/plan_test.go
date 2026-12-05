package deeplink

import (
	"errors"
	"math"
	"strings"
	"testing"

	"gomobile/internal/model"
)

// incidentRaw 复刻“升级后同名 scheme 被第三方抢注、一半深链打不开”时的入口清单：
// 10 个入口分布在 6 个域名，只有 shop/help 两个域名已部署校验文件。
var incidentRaw = []string{
	"app://shop.example.com/item/42?from=push", // 已覆盖
	"app://shop.example.com/cart?utm=c1",       // 已覆盖
	"app://shop.example.com/item/43",           // 已覆盖
	"app://help.example.com/faq",               // 已覆盖
	"app://help.example.com/contact",           // 已覆盖
	"app://order.example.com/order/1001",       // 未覆盖：order（2 条）
	"app://order.example.com/order/1002",
	"app://pay.example.com/callback", // 未覆盖：pay
	"app://m.example.com/home",       // 未覆盖：m
	"app://promo.example.com/summer", // 未覆盖：promo
}

func incidentCoverage() *Coverage {
	return NewCoverage("shop.example.com", "help.example.com")
}

func TestClassifyCoveredEntry(t *testing.T) {
	l, _ := Parse(incidentRaw[0])
	d := Classify(l, incidentCoverage())
	if !d.Covered || d.Class != ClassUniversal {
		t.Fatalf("shop 域名已校验应判为通用链接类：%+v", d)
	}
	if d.HijackRisk || d.Degradable {
		t.Fatal("已覆盖入口不应有抢注风险、不应进入可降级集合")
	}
	if d.UniversalURL != "https://shop.example.com/item/42?from=push" {
		t.Fatalf("通用链接形态不对：%s", d.UniversalURL)
	}
	if d.SchemeURL != "app://shop.example.com/item/42?from=push" {
		t.Fatalf("scheme 形态仍应可重建：%s", d.SchemeURL)
	}
}

func TestClassifyUncoveredSchemeEntry(t *testing.T) {
	l, _ := Parse(incidentRaw[5])
	d := Classify(l, incidentCoverage())
	if d.Covered || d.Class != ClassSchemeFallback {
		t.Fatalf("order 域名未校验应判为 scheme 降级类：%+v", d)
	}
	if !d.HijackRisk || !d.Degradable {
		t.Fatal("未覆盖的自定义 scheme 入口必须同时标记抢注风险与可降级")
	}
	if !strings.HasPrefix(d.SchemeURL, "app://order.example.com/") {
		t.Fatalf("降级形态应为自定义 scheme：%s", d.SchemeURL)
	}
	if !strings.HasPrefix(d.UniversalURL, "https://order.example.com/") {
		t.Fatalf("仍应给出对应的 https 形态：%s", d.UniversalURL)
	}

	// 合取谓词的另一半：未覆盖但本身是 https 网页链接时，
	// 不经过自定义 scheme，不算抢注风险，也不进可降级集合。
	web, _ := Parse("https://news.example.com/a")
	wd := Classify(web, incidentCoverage())
	if wd.Covered || wd.HijackRisk || wd.Degradable {
		t.Fatalf("未覆盖的 https 链接不应计入 scheme 抢注集合：%+v", wd)
	}
}

func TestDegradableSetEqualsUncoveredAtRisk(t *testing.T) {
	entries := make([]*Link, 0, len(incidentRaw))
	for _, raw := range incidentRaw {
		l, err := Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		entries = append(entries, l)
	}
	// 再混入一条未覆盖的 https 链接，验证合取过滤。
	web, _ := Parse("https://news.example.com/a")
	entries = append(entries, web)

	set := DegradableSet(entries, incidentCoverage())
	if len(set) != 5 {
		t.Fatalf("可降级集合应为 5 条未覆盖且有 scheme 风险的入口，实为 %d", len(set))
	}
	// 保持输入顺序：第一条应是 order/1001（原清单第 6 条）。
	if set[0].Host != "order.example.com" || set[0].Path != "/order/1001" {
		t.Fatalf("集合应保持输入顺序，首条不对：%+v", set[0])
	}
	for _, l := range set {
		if incidentCoverage().Covers(l.Host) || !IsCustomScheme(l.Scheme) {
			t.Fatalf("集合成员必须未覆盖且为自定义 scheme：%+v", l)
		}
	}
	if got := EntryCoverageRate(entries[:len(incidentRaw)], incidentCoverage()); got != 0.5 {
		t.Fatalf("入口覆盖率应为 0.5，实为 %.2f", got)
	}
	if EntryCoverageRate(nil, incidentCoverage()) != 1 {
		t.Fatal("空清单覆盖率按 1 处理")
	}
}

func TestPlanBelowThresholdPrioritizesVerifyFiles(t *testing.T) {
	p, err := BuildPlanFromRaw(incidentRaw, incidentCoverage())
	if err != nil {
		t.Fatal(err)
	}
	if p.Total != 10 || p.CoveredCount != 5 || p.UncoveredCount != 5 {
		t.Fatalf("计数不对：%+v", p)
	}
	if p.CoverageRate != 0.5 {
		t.Fatalf("覆盖率应为 0.5，实为 %v", p.CoverageRate)
	}
	if p.Action != ActionAddVerifyFiles || p.AddBranches() {
		t.Fatalf("覆盖率 50%% < 70%% 应优先补校验文件，动作实为 %s", p.Action)
	}
	if p.DegradableCount() != 5 || len(p.Degradable) != 5 {
		t.Fatalf("可降级集合应为 5，实为 %d", p.DegradableCount())
	}
	wantDomains := []string{"m.example.com", "order.example.com", "pay.example.com", "promo.example.com"}
	if strings.Join(p.PendingDomains, ",") != strings.Join(wantDomains, ",") {
		t.Fatalf("待补域名清单应为 %v，实为 %v", wantDomains, p.PendingDomains)
	}
	if p.DomainTotal != 6 || p.DomainCovered != 2 || p.DomainRate != 2.0/6.0 {
		t.Fatalf("域名口径统计不对：total=%d covered=%d rate=%v", p.DomainTotal, p.DomainCovered, p.DomainRate)
	}
	if len(p.PendingFiles) != len(p.PendingDomains)*3 {
		t.Fatalf("每个待补域名应有 3 个校验文件描述，实为 %d", len(p.PendingFiles))
	}
	for _, f := range p.PendingFiles {
		if !strings.HasPrefix(f.URL, "https://"+f.Domain) {
			t.Fatalf("校验文件 URL 不对：%+v", f)
		}
	}
	if !strings.Contains(p.Message, "50.0%") || !strings.Contains(p.Message, "70%") {
		t.Fatalf("结论信息应包含覆盖率与阈值：%s", p.Message)
	}
}

func TestPlanAtBoundaryMaintainsBranches(t *testing.T) {
	// 给 order.example.com 补上校验文件：覆盖入口从 5 升到 7，恰好 70%。
	cov := incidentCoverage()
	cov.Add("order.example.com")
	p := BuildPlan(linksFromRaw(t, incidentRaw), cov)
	if p.CoverageRate != 0.7 {
		t.Fatalf("边界覆盖率应为 0.7，实为 %v", p.CoverageRate)
	}
	if p.Action != ActionMaintainBranches || !p.AddBranches() {
		t.Fatalf("恰好 70%% 含边界应维护降级分支，动作实为 %s", p.Action)
	}
	if p.DegradableCount() != 3 {
		t.Fatalf("剩余可降级集合应为 pay/m/promo 共 3 条，实为 %d", p.DegradableCount())
	}
	want := []string{"m.example.com", "pay.example.com", "promo.example.com"}
	if strings.Join(p.PendingDomains, ",") != strings.Join(want, ",") {
		t.Fatalf("剩余待补域名不对：%v", p.PendingDomains)
	}
	for _, d := range p.Degradable {
		if !d.Degradable || !d.HijackRisk || d.Covered {
			t.Fatalf("降级集合成员标记错误：%+v", d)
		}
	}
}

func TestPlanAboveThresholdAndFullyCovered(t *testing.T) {
	cov := NewCoverage("shop.example.com", "help.example.com",
		"order.example.com", "pay.example.com", "m.example.com", "promo.example.com")
	p := BuildPlan(linksFromRaw(t, incidentRaw), cov)
	if p.Action != ActionMaintainBranches || p.DegradableCount() != 0 {
		t.Fatalf("全部覆盖时不应再有降级集合：action=%s n=%d", p.Action, p.DegradableCount())
	}
	if len(p.PendingDomains) != 0 || len(p.PendingFiles) != 0 {
		t.Fatal("无待补域名时校验文件清单应为空")
	}
	if !strings.Contains(p.Message, "抢注风险归零") {
		t.Fatalf("降级集合为空时结论应说明抢注风险归零：%s", p.Message)
	}
	for _, d := range p.Decisions {
		if !d.Covered || d.HijackRisk || d.Degradable {
			t.Fatalf("全覆盖下所有决策都应是通用链接无风险：%+v", d)
		}
	}
}

func TestPlanCustomThresholdAndInvalidFallback(t *testing.T) {
	entries := linksFromRaw(t, incidentRaw)
	// 阈值 0.5：当前 0.5 恰好达标。
	if p := BuildPlanWithThreshold(entries, incidentCoverage(), 0.5); p.Action != ActionMaintainBranches {
		t.Fatalf("阈值 0.5 且覆盖率 0.5 应达标，实为 %s", p.Action)
	}
	// 阈值 0.6：0.5 < 0.6，应补文件。
	if p := BuildPlanWithThreshold(entries, incidentCoverage(), 0.6); p.Action != ActionAddVerifyFiles {
		t.Fatalf("阈值 0.6 时应补文件，实为 %s", p.Action)
	}
	// 非法阈值回落默认 0.7：0.5 < 0.7 → 补文件。
	for _, bad := range []float64{0, -1, 1.5, math.NaN()} {
		p := BuildPlanWithThreshold(entries, incidentCoverage(), bad)
		if p.Threshold != DefaultCoverageThreshold || p.Action != ActionAddVerifyFiles {
			t.Fatalf("非法阈值 %v 应回落 0.7 并补文件，got threshold=%v action=%s", bad, p.Threshold, p.Action)
		}
	}
}

func TestBuildPlanFromRawWrapsParseError(t *testing.T) {
	_, err := BuildPlanFromRaw([]string{"app://ok.example.com/x", "not-a-link"}, NewCoverage())
	if err == nil {
		t.Fatal("含非法入口应返回错误")
	}
	if !errors.Is(err, model.ErrBadOption) {
		t.Fatalf("解析错误应可追溯到 model.ErrBadOption：%v", err)
	}
	if !strings.Contains(err.Error(), "入口[1]") {
		t.Fatalf("错误应带入口序号：%v", err)
	}
}

func TestClassifyRaw(t *testing.T) {
	d, err := ClassifyRaw("app://shop.example.com/item/1", incidentCoverage())
	if err != nil {
		t.Fatal(err)
	}
	if !d.Covered || d.Class != ClassUniversal {
		t.Fatalf("ClassifyRaw 分类错误：%+v", d)
	}
	if _, err := ClassifyRaw("bad-link", NewCoverage()); !errors.Is(err, model.ErrBadOption) {
		t.Fatalf("非法原始链接应返回 ErrBadOption 包装错误，got %v", err)
	}
}

// TestEndToEndCoveragePolicy 端到端复述反馈中的治理路径：
// 现状覆盖率不足七成 → 先补校验文件而非加分支；
// 按入口收益补一个高流量域名后跨过七成边界 → 转为维护小集合降级分支；
// 全部域名校验完成 → 降级集合消失，抢注面归零。
func TestEndToEndCoveragePolicy(t *testing.T) {
	cov := incidentCoverage()

	// 阶段一：事故现状，50% 覆盖。
	plan1, err := BuildPlanFromRaw(incidentRaw, cov)
	if err != nil {
		t.Fatal(err)
	}
	if plan1.Action != ActionAddVerifyFiles {
		t.Fatalf("阶段一应决策补校验文件：%s", plan1.Action)
	}
	if plan1.DegradableCount() != 5 {
		t.Fatalf("阶段一可降级集合应为 5：%d", plan1.DegradableCount())
	}

	// 阶段二：为入口数最多的未覆盖域名 order.example.com 部署校验文件。
	cov.Add("order.example.com")
	plan2 := BuildPlan(linksFromRaw(t, incidentRaw), cov)
	if plan2.CoverageRate < DefaultCoverageThreshold {
		t.Fatalf("补完 order 后应达到阈值：%v", plan2.CoverageRate)
	}
	if plan2.Action != ActionMaintainBranches {
		t.Fatalf("达标后应转为维护降级分支：%s", plan2.Action)
	}
	if plan2.DegradableCount() != 3 {
		t.Fatalf("阶段二剩余可降级集合应为 3：%d", plan2.DegradableCount())
	}
	for _, d := range plan2.Degradable {
		if d.SchemeURL == "" || !strings.Contains(d.SchemeURL, "app://") {
			t.Fatalf("降级分支必须给出可用的自定义 scheme 地址：%+v", d)
		}
	}

	// 阶段三：补齐其余域名的校验文件。
	for _, d := range plan2.PendingDomains {
		cov.Add(d)
	}
	plan3 := BuildPlan(linksFromRaw(t, incidentRaw), cov)
	if plan3.Action != ActionMaintainBranches || plan3.DegradableCount() != 0 {
		t.Fatalf("全覆盖后降级集合应为空：action=%s n=%d", plan3.Action, plan3.DegradableCount())
	}
}

func linksFromRaw(t *testing.T, raws []string) []*Link {
	t.Helper()
	out := make([]*Link, 0, len(raws))
	for _, raw := range raws {
		l, err := Parse(raw)
		if err != nil {
			t.Fatalf("测试数据解析失败 %q: %v", raw, err)
		}
		out = append(out, l)
	}
	return out
}
