package deeplink

import (
	"fmt"
	"net/url"
	"path"
	"sort"
	"strings"

	"gomobile/internal/model"
)

// normalizePath 规范化 URL 路径：空路径视为根，补前导斜杠，用 path.Clean
// 消解重复斜杠、"." 与 ".."，并去掉非根路径的末尾斜杠。
// 路由匹配与“路径是否一致”都以规范化后的形式为准。
func normalizePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = path.Clean(p)
	if p == "" {
		return "/"
	}
	return p
}

// RouteTable 是网页侧维护的路由表，与 App 路由同构（“同样的路由表”）。
//
// 深链回退的保真度等于路径一致率：App 的目标路径只有在这张表里登记了
// 同路径网页路由时，未装 App 的用户才能被送到同一个目标页（例如商品详情），
// 而不是被丢到首页重新找。表里未命中的路径不应伪造同路径地址（可能 404），
// 回退链据此跳过网页层、落到商店层。
//
// 表的 value 是 App 路径对应的网页路径；留空表示与 App 完全同路径，
// 这是默认且推荐的用法 —— 同路径回退相对首页回退的到达占比高出约五成。
type RouteTable struct {
	// origin 是网页站点基址（含可选 base path，不含末尾斜杠），如
	// "https://shop.example.com" 或 "https://m.example.com/h5"。
	// 为空时 WebURL 退化为 "https://<深链 host>"，与包级 Fallback 约定一致。
	origin string
	// routes 的 key 为规范化后的 App 路径，value 为规范化后的网页路径。
	routes map[string]string
}

// NewRouteTable 建路由表。webOrigin 可为空；routes 的 key 是 App 路径，
// value 是对应网页路径，value 留空表示同路径。
func NewRouteTable(webOrigin string, routes map[string]string) (*RouteTable, error) {
	origin := strings.TrimRight(strings.TrimSpace(webOrigin), "/")
	if origin != "" {
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("%w: 网页基址必须是 http(s) 绝对地址: %q", model.ErrBadOption, webOrigin)
		}
	}
	rt := &RouteTable{origin: origin, routes: make(map[string]string, len(routes))}
	for appPath, webPath := range routes {
		key := normalizePath(appPath)
		wp := strings.TrimSpace(webPath)
		if wp == "" {
			wp = key
		} else {
			wp = normalizePath(wp)
		}
		rt.routes[key] = wp
	}
	return rt, nil
}

// Origin 返回网页基址（可能为空）。
func (t *RouteTable) Origin() string {
	if t == nil {
		return ""
	}
	return t.origin
}

// Size 返回路由条数，即网页侧可承接的 App 目标页数。
func (t *RouteTable) Size() int {
	if t == nil {
		return 0
	}
	return len(t.routes)
}

// Lookup 查 App 路径对应的网页路径；未登记返回 ok=false。
func (t *RouteTable) Lookup(appPath string) (webPath string, ok bool) {
	if t == nil {
		return "", false
	}
	wp, ok := t.routes[normalizePath(appPath)]
	return wp, ok
}

// SamePath 报告该 App 路径在网页侧是否保持同路径（路径一致，回退保真）。
func (t *RouteTable) SamePath(appPath string) bool {
	webPath, ok := t.Lookup(appPath)
	return ok && webPath == normalizePath(appPath)
}

// ConsistencyRate 计算一组深链路径的路径一致率：命中路由且网页路径与
// App 路径完全相同的比例。回退保真度等于该比率 —— 1.0 表示每条深链都能
// 同路径到达目标页，0.0 表示只能退回首页或商店。空样本返回 0。
func (t *RouteTable) ConsistencyRate(paths []string) float64 {
	if t == nil || len(paths) == 0 {
		return 0
	}
	consistent := 0
	for _, p := range paths {
		if t.SamePath(p) {
			consistent++
		}
	}
	return float64(consistent) / float64(len(paths))
}

// WebURL 构造网页回退地址：基址 + 映射后的网页路径，并带上深链查询参数
// （参数名按字典序编码，保证输出确定）。路由未登记时返回 ok=false，
// 调用方应转去商店层，而不是拼一个首页地址。
//
// host 仅在表未配置 webOrigin 时用作网页主机名，通常传 Link.Host。
func (t *RouteTable) WebURL(appPath, host string, params map[string]string) (string, bool) {
	if t == nil {
		return "", false
	}
	webPath, ok := t.Lookup(appPath)
	if !ok {
		return "", false
	}
	origin := t.origin
	if origin == "" {
		if strings.TrimSpace(host) == "" {
			return "", false
		}
		origin = "https://" + strings.TrimSpace(host)
	}
	u, err := url.Parse(origin + webPath)
	if err != nil {
		return "", false
	}
	q := u.Query()
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		q.Set(k, params[k])
	}
	u.RawQuery = q.Encode()
	return u.String(), true
}
