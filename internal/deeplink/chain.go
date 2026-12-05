package deeplink

import (
	"fmt"
	"net/url"
	"strings"

	"gomobile/internal/model"
)

// Carrier 是回退链上的一个载体。
type Carrier string

const (
	// CarrierApp 应用层：直接用原始深链唤起 App 内目标页，路径零损耗，优先级最高。
	CarrierApp Carrier = "app"
	// CarrierWeb 网页层：App 未安装或无法唤起时，由同构路由表承接的同路径网页。
	CarrierWeb Carrier = "web"
	// CarrierStore 商店层：网页侧没有同路径路由（或网页不可用）时，
	// 引导用户去 App Store / 应用市场安装，是链的最后一环。
	CarrierStore Carrier = "store"
)

// priorityOrder 是载体按可用性（即目标到达保真度）排序的固定优先级：
// 应用直达目标页 > 网页同路径承接 > 商店安装落地。
var priorityOrder = []Carrier{CarrierApp, CarrierWeb, CarrierStore}

// Rank 返回载体在三层链中的固定序号，越小越优先；未知载体排在最后。
func (c Carrier) Rank() int {
	for i, pc := range priorityOrder {
		if pc == c {
			return i
		}
	}
	return len(priorityOrder)
}

// String 返回载体的英文标识，便于日志与断言。
func (c Carrier) String() string { return string(c) }

// Label 返回载体的中文名称，便于演示与日志阅读。
func (c Carrier) Label() string {
	switch c {
	case CarrierApp:
		return "应用"
	case CarrierWeb:
		return "网页"
	case CarrierStore:
		return "商店"
	default:
		return string(c)
	}
}

// PrioritySet 是回退优先级的集合：元素按可用性从高到低排列。
//
// 集合的基数 Len 等于这条深链当前可回退的载体数 —— 某个载体不可用
// （网页路由未登记、商店地址未配置）时它不进入集合，而不是用首页顶替。
type PrioritySet []Carrier

// Len 返回集合中的载体数，即可回退载体数。
func (s PrioritySet) Len() int { return len(s) }

// Contains 报告集合是否包含指定载体。
func (s PrioritySet) Contains(c Carrier) bool {
	for _, pc := range s {
		if pc == c {
			return true
		}
	}
	return false
}

// SelectPriority 从“当前可回退的载体”中按固定优先级筛出有序集合。
// 传入重复载体自动去重；返回长度恒等于可用载体数。
func SelectPriority(available ...Carrier) PrioritySet {
	seen := make(map[Carrier]struct{}, len(available))
	for _, c := range available {
		seen[c] = struct{}{}
	}
	out := make(PrioritySet, 0, len(seen))
	for _, c := range priorityOrder {
		if _, ok := seen[c]; ok {
			out = append(out, c)
		}
	}
	return out
}

// Hop 是回退链中的一层，对应一个载体及其实际打开地址。
type Hop struct {
	// Carrier 是本层载体。
	Carrier Carrier
	// Priority 是本层在有序优先级集合中的序号，从 0 开始。
	Priority int
	// URL 是本层要打开的地址。
	URL string
	// Path 是本层承载的目标路径；商店层没有目标路径，为空。
	Path string
	// SamePath 表示本层地址是否保持深链原路径（保真度判定）。
	SamePath bool
}

// Chain 是一条深链的三层回退链的可用子集，Hops 与 Priority 一一对应、同序。
type Chain struct {
	Link     *Link
	Priority PrioritySet
	Hops     []Hop
}

// Len 返回链上的层数，即可回退的载体数。
func (c *Chain) Len() int {
	if c == nil {
		return 0
	}
	return len(c.Hops)
}

// Carriers 按优先级返回载体集合的副本。
func (c *Chain) Carriers() []Carrier {
	if c == nil || len(c.Priority) == 0 {
		return nil
	}
	return append([]Carrier(nil), c.Priority...)
}

// URLs 按优先级返回各层地址。
func (c *Chain) URLs() []string {
	if c == nil {
		return nil
	}
	out := make([]string, len(c.Hops))
	for i, h := range c.Hops {
		out[i] = h.URL
	}
	return out
}

// First 返回优先级最高的一层（正常应先尝试的地址）；空链返回 false。
func (c *Chain) First() (Hop, bool) {
	if c == nil || len(c.Hops) == 0 {
		return Hop{}, false
	}
	return c.Hops[0], true
}

// Hop 按载体取对应层；不存在（该载体对本链接不可用）返回 false。
func (c *Chain) Hop(carrier Carrier) (Hop, bool) {
	if c == nil {
		return Hop{}, false
	}
	for _, h := range c.Hops {
		if h.Carrier == carrier {
			return h, true
		}
	}
	return Hop{}, false
}

// ChainConfig 是回退链的装配参数，全部由调用方注入。
type ChainConfig struct {
	// WebOrigin 网页侧站点基址（如 https://shop.example.com）。
	// 留空时网页层沿用深链 host（与包级 Fallback 同一约定）。
	WebOrigin string
	// Routes 是网页侧与 App 对齐的路由表：App 路径 -> 网页路径；
	// value 留空表示同路径。nil/空表示没有任何网页路由，网页层不可用。
	Routes map[string]string
	// StoreURL 是商店落地页（App Store / 应用市场，支持 https 与 market 等 scheme）。
	// 留空时商店层不可用。
	StoreURL string
}

// ChainBuilder 用路由表与商店地址为深链构建回退链。
type ChainBuilder struct {
	table    *RouteTable
	storeURL string
}

// NewChainBuilder 校验并构建 ChainBuilder。网页基址非法或商店地址不是绝对 URL
// 时返回 model.ErrBadOption 包装错误。
func NewChainBuilder(cfg ChainConfig) (*ChainBuilder, error) {
	table, err := NewRouteTable(cfg.WebOrigin, cfg.Routes)
	if err != nil {
		return nil, err
	}
	storeURL := strings.TrimSpace(cfg.StoreURL)
	if storeURL != "" {
		u, err := url.Parse(storeURL)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return nil, fmt.Errorf("%w: 商店地址必须是带 scheme 与 host 的绝对 URL: %q",
				model.ErrBadOption, cfg.StoreURL)
		}
	}
	return &ChainBuilder{table: table, storeURL: storeURL}, nil
}

// RouteTable 返回构建器持有的路由表，供调用方统计路径一致率等。
func (b *ChainBuilder) RouteTable() *RouteTable {
	if b == nil {
		return nil
	}
	return b.table
}

// Build 为一条已解析深链生成回退链。
//
// 链按可用性固定排序：先放应用层原始深链；路由表命中才放网页层同路径地址
// （未命中绝不回首页）；配置了商店地址才放商店层。最终 Priority 集合的大小
// 等于实际可回退的载体数。l 为 nil 时返回 nil。
func (b *ChainBuilder) Build(l *Link) *Chain {
	if b == nil || l == nil {
		return nil
	}
	c := &Chain{Link: l}

	// 第一层：应用。原始深链本身就是唤起 App 目标页的最保真地址。
	appPath := normalizePath(l.Path)
	c.Hops = append(c.Hops, Hop{
		Carrier:  CarrierApp,
		URL:      appURL(l),
		Path:     appPath,
		SamePath: true,
	})

	// 第二层：网页。只有路由表登记了同构路由才启用，首页不在候选里。
	if webURL, ok := b.table.WebURL(l.Path, l.Host, l.Params); ok {
		webPath, _ := b.table.Lookup(l.Path)
		c.Hops = append(c.Hops, Hop{
			Carrier:  CarrierWeb,
			URL:      webURL,
			Path:     webPath,
			SamePath: webPath == appPath,
		})
	}

	// 第三层：商店。网页接不住时的安装兜底。
	if b.storeURL != "" {
		c.Hops = append(c.Hops, Hop{
			Carrier: CarrierStore,
			URL:     b.storeURL,
		})
	}

	carriers := make([]Carrier, len(c.Hops))
	for i, h := range c.Hops {
		c.Hops[i].Priority = i
		carriers[i] = h.Carrier
	}
	// 经统一的优先级选择器定型，保证集合顺序与“集合大小=可回退载体数”不变量。
	c.Priority = SelectPriority(carriers...)
	return c
}

// BuildChain 是 NewChainBuilder(cfg).Build(l) 的便捷封装；配置非法时返回错误。
func BuildChain(l *Link, cfg ChainConfig) (*Chain, error) {
	b, err := NewChainBuilder(cfg)
	if err != nil {
		return nil, err
	}
	return b.Build(l), nil
}

// appURL 还原应用层地址：优先用解析时保留的原始文本，
// 直接构造的 Link 则按 scheme/host/path/params 重新编码。
func appURL(l *Link) string {
	if l.Raw != "" {
		return l.Raw
	}
	u := url.URL{Scheme: l.Scheme, Host: l.Host, Path: l.Path}
	q := url.Values{}
	for k, v := range l.Params {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	return u.String()
}
