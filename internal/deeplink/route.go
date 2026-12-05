package deeplink

import (
	"net/url"
	"sort"
	"strings"
)

// queryString 把参数确定性地编码成 query（按 key 排序），
// 保证同一条入口每次重建出的链接一致，便于清单与测试比对。
func queryString(params map[string]string) string {
	if len(params) == 0 {
		return ""
	}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	q := url.Values{}
	for _, k := range keys {
		q.Set(k, params[k])
	}
	return q.Encode()
}

// buildURL 按给定 scheme 与 host 重建链接。
func buildURL(scheme, host, path string, params map[string]string) string {
	if path == "" {
		path = "/"
	}
	u := &url.URL{Scheme: scheme, Host: host, Path: path, RawQuery: queryString(params)}
	return u.String()
}

// SchemeURL 返回入口的自定义 scheme 形态（如 app://shop/item/42?from=push）。
// 这是域名未校验时只能退回的形态：同名 scheme 可被第三方 App 注册，
// 系统可能把链接分给抢注方，因此自带抢注风险。
func (l *Link) SchemeURL() string {
	if l == nil {
		return ""
	}
	return buildURL(l.Scheme, l.Host, l.Path, l.Params)
}

// UniversalURL 返回入口对应的通用链接形态（https://<host><path>?params）。
// 域名已通过校验时，系统凭校验文件确认归属，链接只会落到我们的 App，
// 不存在同名 scheme 抢注问题；App 未安装时则由浏览器打开同一 https 地址。
func (l *Link) UniversalURL() string {
	if l == nil {
		return ""
	}
	return buildURL("https", l.Host, l.Path, l.Params)
}

// IsCustomScheme 报告 scheme 是否为 App 自定义 scheme（而非 http/https 网页链接）。
// 自定义 scheme 没有系统级域名归属校验，是抢注风险的来源。
func IsCustomScheme(scheme string) bool {
	s := strings.ToLower(strings.TrimSpace(scheme))
	return s != "" && s != "http" && s != "https"
}
