package deeplink

import (
	"net"
	"net/url"
	"sort"
	"strings"
)

// 通用链接校验文件的标准部署路径。
//
// 通用链接（iOS Universal Links / Android App Links）之所以能免于同名 scheme
// 抢注，是因为系统会拉取域名上的校验文件、确认域名归属我们的 App：
//   - iOS：https://<domain>/.well-known/apple-app-site-association
//     （兼容旧路径 /apple-app-site-association）
//   - Android：https://<domain>/.well-known/assetlinks.json
//
// 每新增一个域名就要配一份校验文件，成本随域名数线性上升——这正是本包
// 覆盖率策略要权衡的成本来源。
const (
	IOSAssociatedDomainsPath = "/.well-known/apple-app-site-association"
	IOSLegacyAASAPath        = "/apple-app-site-association"
	AndroidAssetLinksPath    = "/.well-known/assetlinks.json"
)

// VerifyFile 描述某个已/待校验域名上需要部署的一份校验文件。
type VerifyFile struct {
	Domain   string // 归属域名，已归一化为小写无端口形式
	Platform string // "ios" 或 "android"
	Path     string // 相对 https://<domain> 的部署路径
	URL      string // 完整拉取地址
}

// RequiredVerifyFiles 返回一个域名需要部署的全部标准校验文件
// （iOS 两份路径互为兼容，Android 一份）。
func RequiredVerifyFiles(domain string) []VerifyFile {
	d := NormalizeDomain(domain)
	return []VerifyFile{
		{Domain: d, Platform: "ios", Path: IOSAssociatedDomainsPath,
			URL: "https://" + d + IOSAssociatedDomainsPath},
		{Domain: d, Platform: "ios-legacy", Path: IOSLegacyAASAPath,
			URL: "https://" + d + IOSLegacyAASAPath},
		{Domain: d, Platform: "android", Path: AndroidAssetLinksPath,
			URL: "https://" + d + AndroidAssetLinksPath},
	}
}

// NormalizeDomain 把入口里的域名归一化为可比对的形式：
// 去空白、小写、去掉 scheme 与路径、去掉端口、去掉末尾点。
// 入参既可以是裸域名（shop.example.com），也可以是 URL
// （https://shop.example.com/item/42）或 host:port。
func NormalizeDomain(domain string) string {
	s := strings.TrimSpace(domain)
	if s == "" {
		return ""
	}
	// 传入完整 URL 时取 host；没有 scheme 时 url.Parse 会把整串当成 Path，
	// 所以先补一个伪 scheme 再解析。
	if !strings.Contains(s, "://") {
		s = "//" + s
	}
	if u, err := url.Parse(s); err == nil && u.Host != "" {
		s = u.Host
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimSuffix(s, ".")
	// 容忍误填的通配前缀；通配覆盖不在精确校验模型内，按其主体域名登记。
	s = strings.TrimPrefix(s, "*.")
	return s
}

// Coverage 是“已在通用链接覆盖内”的域名集合。
//
// 只有确认校验文件已经部署、系统可拉取并通过归属校验的域名才应加入；
// 它是分类时“可证明已覆盖”的唯一证据来源。零值可用（空集合）。
type Coverage struct {
	verified map[string]struct{}
}

// NewCoverage 用一组已校验域名建覆盖表；重复与大小写差异会被归一化去重。
func NewCoverage(domains ...string) *Coverage {
	c := &Coverage{verified: make(map[string]struct{}, len(domains))}
	for _, d := range domains {
		c.Add(d)
	}
	return c
}

// Add 登记一个已校验域名。
func (c *Coverage) Add(domain string) {
	if c == nil {
		return
	}
	d := NormalizeDomain(domain)
	if d == "" {
		return
	}
	if c.verified == nil {
		c.verified = make(map[string]struct{})
	}
	c.verified[d] = struct{}{}
}

// Covers 报告域名是否已被通用链接覆盖（精确匹配归一化后的域名）。
// nil 接收者与零值均视为未覆盖。
func (c *Coverage) Covers(domain string) bool {
	if c == nil || c.verified == nil {
		return false
	}
	d := NormalizeDomain(domain)
	if d == "" {
		return false
	}
	_, ok := c.verified[d]
	return ok
}

// Len 返回已校验域名数。
func (c *Coverage) Len() int {
	if c == nil || c.verified == nil {
		return 0
	}
	return len(c.verified)
}

// Domains 返回已校验域名的有序列表，便于日志与清单输出。
func (c *Coverage) Domains() []string {
	if c == nil || len(c.verified) == 0 {
		return nil
	}
	out := make([]string, 0, len(c.verified))
	for d := range c.verified {
		out = append(out, d)
	}
	sort.Strings(out)
	return out
}
