package deeplink

import (
	"fmt"
	"math"
	"sort"
)

// DefaultCoverageThreshold 是覆盖率决策阈值：入口口径覆盖率达到 70%
// （含边界）才允许为未覆盖入口维护自定义 scheme 降级分支；低于它时
// 可降级集合会膨胀到不可维护，应优先补校验文件。
const DefaultCoverageThreshold = 0.70

// Class 是入口按“域名是否已校验”得到的两类划分。
type Class int

const (
	// ClassUniversal 表示入口域名已在通用链接覆盖内、可证明归属我方：
	// 直接走 https 通用链接，系统校验域名归属，不需要自定义 scheme 降级分支。
	ClassUniversal Class = iota
	// ClassSchemeFallback 表示域名未校验、不在通用链接覆盖内：
	// 只能退回自定义 scheme，接受同名 scheme 被第三方抢注的风险，
	// 因而属于“可降级入口集合”，需要保留降级分支。
	ClassSchemeFallback
)

// String 便于日志与清单输出。
func (c Class) String() string {
	switch c {
	case ClassUniversal:
		return "universal-covered"
	case ClassSchemeFallback:
		return "scheme-fallback"
	}
	return "unknown"
}

// Action 是覆盖率摸底之后应采取的治理动作。
type Action int

const (
	// ActionMaintainBranches 表示覆盖率达标：可降级集合规模可控，
	// 为集合内入口维护自定义 scheme 降级分支即可。
	ActionMaintainBranches Action = iota
	// ActionAddVerifyFiles 表示覆盖率低于阈值：可降级集合膨胀到不可维护，
	// 优先为未校验域名补部署校验文件以扩大覆盖，而不是继续加降级分支。
	ActionAddVerifyFiles
)

// String 便于日志与演示输出。
func (a Action) String() string {
	switch a {
	case ActionMaintainBranches:
		return "maintain-scheme-branches"
	case ActionAddVerifyFiles:
		return "add-verification-files"
	}
	return "unknown"
}

// Decision 是单个入口的分类结论与两种链接形态。
type Decision struct {
	Link *Link // 解析后的入口

	Domain  string // 归一化后的归属域名（取 Link.Host）
	Class   Class  // 两类划分
	Covered bool   // 域名是否已被通用链接覆盖（可证明）

	// HijackRisk 表示该入口是否仍暴露于同名 scheme 抢注风险。
	// 已覆盖入口走校验过的通用链接，风险为无；未覆盖入口只能走
	// 可被同名注册的自定义 scheme，风险为有。
	HijackRisk bool

	// Degradable 表示是否属于“可降级入口集合”：
	// 未覆盖且仍有抢注风险——正是需要维护自定义 scheme 降级分支的入口。
	Degradable bool

	UniversalURL string // 覆盖时采用的通用链接形态
	SchemeURL    string // 未覆盖时退回的自定义 scheme 形态
}

// Classify 对单个入口按覆盖表分类。cov 为 nil 时视为空覆盖表。
func Classify(l *Link, cov *Coverage) Decision {
	d := Decision{Link: l}
	if l == nil {
		return d
	}
	d.Domain = NormalizeDomain(l.Host)
	d.UniversalURL = l.UniversalURL()
	d.SchemeURL = l.SchemeURL()

	covered := cov.Covers(l.Host)
	d.Covered = covered
	if covered {
		d.Class = ClassUniversal
		// 通用链接经系统域名归属校验，第三方即使注册同名 scheme
		// 也截不走 https 入口，故无抢注风险、不需要降级分支。
		d.HijackRisk = false
		d.Degradable = false
		return d
	}

	d.Class = ClassSchemeFallback
	// 覆盖外只能退回自定义 scheme；若入口本身就是 http/https 网页链接，
	// 则不经过自定义 scheme，不计入抢注风险集合（当前深链清单均为
	// 自有自定义 scheme 入口，两种条件在此重合）。
	d.HijackRisk = IsCustomScheme(l.Scheme)
	d.Degradable = d.HijackRisk
	return d
}

// ClassifyRaw 解析一条原始深链并分类；解析失败时返回包装错误。
func ClassifyRaw(raw string, cov *Coverage) (Decision, error) {
	l, err := Parse(raw)
	if err != nil {
		return Decision{}, err
	}
	return Classify(l, cov), nil
}

// DegradableSet 解出“可降级入口集合”：未在通用链接覆盖内、
// 且仍有同名 scheme 抢注风险的入口，保持输入顺序返回。
// 集合大小即 len(结果)，也就是题目所述“未覆盖且仍有抢注风险的入口数”。
func DegradableSet(entries []*Link, cov *Coverage) []*Link {
	out := make([]*Link, 0)
	for _, l := range entries {
		if d := Classify(l, cov); d.Degradable {
			out = append(out, l)
		}
	}
	return out
}

// EntryCoverageRate 计算入口口径的通用链接覆盖率：
// 已覆盖入口数 / 入口总数。空清单按 1 处理（没有需要治理的入口）。
func EntryCoverageRate(entries []*Link, cov *Coverage) float64 {
	if len(entries) == 0 {
		return 1
	}
	covered := 0
	for _, l := range entries {
		if cov.Covers(l.Host) {
			covered++
		}
	}
	return float64(covered) / float64(len(entries))
}

// Plan 是一次入口摸底与治理决策的完整结果。
type Plan struct {
	Threshold float64 // 实际使用的覆盖率阈值

	Total          int     // 入口总数
	CoveredCount   int     // 已覆盖入口数
	UncoveredCount int     // 未覆盖入口数
	CoverageRate   float64 // 入口口径覆盖率 = CoveredCount / Total

	DomainTotal   int     // 清单涉及的去重域名数
	DomainCovered int     // 其中已校验域名数
	DomainRate    float64 // 域名口径覆盖率（用于估算校验文件成本）

	Decisions  []Decision // 每个入口的分类结论，与输入同序
	Covered    []Decision // 已覆盖入口
	Degradable []Decision // 可降级入口集合 D（未覆盖且有抢注风险）

	// PendingDomains 是尚未校验的去重域名，按字典序排列；
	// 为它们补校验文件的成本随域名数线性，即补建清单。
	PendingDomains []string
	// PendingFiles 是 PendingDomains 上需要部署的标准校验文件清单。
	PendingFiles []VerifyFile

	Action  Action // 按阈值得出的治理动作
	Message string // 面向日志/演示的一句话结论
}

// BuildPlan 用默认 70% 阈值生成治理计划。
func BuildPlan(entries []*Link, cov *Coverage) *Plan {
	return BuildPlanWithThreshold(entries, cov, DefaultCoverageThreshold)
}

// BuildPlanWithThreshold 用自定义阈值生成治理计划。
// 阈值不在 (0,1] 区间时回落到 DefaultCoverageThreshold，避免调用方
// 传入 0/负数/大于 1 的值导致策略永远偏向某一侧。
func BuildPlanWithThreshold(entries []*Link, cov *Coverage, threshold float64) *Plan {
	if threshold <= 0 || threshold > 1 || math.IsNaN(threshold) {
		threshold = DefaultCoverageThreshold
	}

	p := &Plan{Threshold: threshold, Total: len(entries)}
	domainSeen := make(map[string]struct{})
	pendingSeen := make(map[string]struct{})

	for _, l := range entries {
		d := Classify(l, cov)
		p.Decisions = append(p.Decisions, d)
		if d.Covered {
			p.CoveredCount++
			p.Covered = append(p.Covered, d)
		} else {
			p.UncoveredCount++
			if d.Degradable {
				p.Degradable = append(p.Degradable, d)
			}
			if d.Domain != "" {
				pendingSeen[d.Domain] = struct{}{}
			}
		}
		if d.Domain != "" {
			domainSeen[d.Domain] = struct{}{}
		}
	}

	if p.Total > 0 {
		p.CoverageRate = float64(p.CoveredCount) / float64(p.Total)
	} else {
		p.CoverageRate = 1
	}

	p.DomainTotal = len(domainSeen)
	for d := range domainSeen {
		if cov.Covers(d) {
			p.DomainCovered++
		}
	}
	if p.DomainTotal > 0 {
		p.DomainRate = float64(p.DomainCovered) / float64(p.DomainTotal)
	}

	p.PendingDomains = make([]string, 0, len(pendingSeen))
	for d := range pendingSeen {
		p.PendingDomains = append(p.PendingDomains, d)
	}
	sort.Strings(p.PendingDomains)
	for _, d := range p.PendingDomains {
		p.PendingFiles = append(p.PendingFiles, RequiredVerifyFiles(d)...)
	}

	// 阈值规则：覆盖率达标（含恰好 70%）时，可降级集合占比不超过 30%，
	// 规模可维护，按集合逐入口保留 scheme 降级分支；
	// 低于阈值时集合膨胀，新增降级分支只会放大抢注面与维护成本，
	// 应转为补校验文件扩大通用链接覆盖。
	if p.CoverageRate >= threshold {
		p.Action = ActionMaintainBranches
		switch {
		case len(p.Degradable) == 0:
			p.Message = fmt.Sprintf(
				"入口覆盖率 %.1f%% ≥ 阈值 %.0f%%：全部 %d 个入口均已在通用链接覆盖内，可降级集合为空，无需自定义 scheme 降级分支，同名 scheme 抢注风险归零",
				p.CoverageRate*100, p.Threshold*100, p.Total)
		default:
			p.Message = fmt.Sprintf(
				"入口覆盖率 %.1f%% ≥ 阈值 %.0f%%：可降级集合 %d/%d 规模可控，为这些入口维护自定义 scheme 降级分支（仍有抢注风险）；已覆盖 %d 个入口直接走通用链接",
				p.CoverageRate*100, p.Threshold*100, len(p.Degradable), p.Total, p.CoveredCount)
		}
	} else {
		p.Action = ActionAddVerifyFiles
		p.Message = fmt.Sprintf(
			"入口覆盖率 %.1f%% < 阈值 %.0f%%：可降级集合 %d/%d 膨胀到不可维护，优先为 %d 个未校验域名补部署校验文件（成本按域名线性），不新增降级分支",
			p.CoverageRate*100, p.Threshold*100, len(p.Degradable), p.Total, len(p.PendingDomains))
	}
	return p
}

// BuildPlanFromRaw 先批量 Parse 原始入口再生成计划；
// 任一条解析失败都会带上序号与原始内容返回错误。
func BuildPlanFromRaw(raws []string, cov *Coverage) (*Plan, error) {
	entries := make([]*Link, 0, len(raws))
	for i, raw := range raws {
		l, err := Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("入口[%d] %q 解析失败: %w", i, raw, err)
		}
		entries = append(entries, l)
	}
	return BuildPlan(entries, cov), nil
}

// DegradableCount 是可降级入口集合大小的便捷访问。
func (p *Plan) DegradableCount() int {
	if p == nil {
		return 0
	}
	return len(p.Degradable)
}

// AddBranches 报告当前计划是否应走“维护降级分支”动作。
func (p *Plan) AddBranches() bool {
	return p != nil && p.Action == ActionMaintainBranches
}
