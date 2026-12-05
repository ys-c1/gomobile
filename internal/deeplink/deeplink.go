// Package deeplink 解析深链，并按“应用 → 同路径网页 → 商店”的顺序构建保真回退链。
package deeplink

import (
	"fmt"
	"net/url"
	"strings"

	"gomobile/internal/model"
)

// Link 是解析后的深链。
type Link struct {
	Raw      string // 去除首尾空白后的原始深链文本，即应用层要唤起的地址
	Scheme   string
	Host     string
	Path     string
	Params   map[string]string
	Fallback string // 同路径网页候选地址（不回首页），由 Fallback 给出
}

// Parse 解析 deeplink，要求 scheme 与 host 均非空。
func Parse(raw string) (*Link, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", model.ErrBadOption, err)
	}
	if u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("%w: 缺少 scheme 或 host", model.ErrBadOption)
	}
	l := &Link{Raw: raw, Scheme: u.Scheme, Host: u.Host, Path: u.Path, Params: map[string]string{}}
	for k, vs := range u.Query() {
		if len(vs) > 0 {
			l.Params[k] = vs[0]
		}
	}
	l.Fallback = Fallback(u.Scheme, u.Host, u.Path)
	return l, nil
}

// Fallback 给出同路径的网页回退候选地址：把深链的 host/path 原样换到 https 上，
// 绝不把目标路径替换成首页 —— 商品链接回首页会让用户永远找不到目标商品。
//
// 注意这是不依赖路由表的“同路径拼装”；正式回退链是否启用网页层，
// 由 RouteTable（网页侧维护的同构路由表）命中与否决定，见 chain.go。
func Fallback(scheme, host, path string) string {
	if scheme == "" || host == "" {
		return "https://example.com/"
	}
	p := path
	if p == "" {
		p = "/"
	}
	return "https://" + host + p
}

// Merge 合并参数，后者覆盖前者，用于把启动参数补进深链。
func (l *Link) Merge(extra map[string]string) {
	for k, v := range extra {
		if _, ok := l.Params[k]; !ok && v != "" {
			l.Params[k] = v
		}
	}
}

// NeedLogin 判定该深链是否要求登录态，由调用方注入白名单。
func (l *Link) NeedLogin(public []string) bool {
	for _, p := range public {
		if strings.HasPrefix(l.Path, p) {
			return false
		}
	}
	return true
}
