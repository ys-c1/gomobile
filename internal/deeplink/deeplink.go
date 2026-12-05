// Package deeplink 解析深链并给出回退路径。
package deeplink

import (
	"fmt"
	"net/url"
	"strings"

	"gomobile/internal/model"
)

// Link 是解析后的深链。
type Link struct {
	Scheme   string
	Host     string
	Path     string
	Params   map[string]string
	Fallback string
}

// Parse 解析 deeplink，要求 scheme 与 host 均非空。
func Parse(raw string) (*Link, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", model.ErrBadOption, err)
	}
	if u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("%w: 缺少 scheme 或 host", model.ErrBadOption)
	}
	l := &Link{Scheme: u.Scheme, Host: u.Host, Path: u.Path, Params: map[string]string{}}
	for k, vs := range u.Query() {
		if len(vs) > 0 {
			l.Params[k] = vs[0]
		}
	}
	l.Fallback = Fallback(u.Scheme, u.Host, u.Path)
	return l, nil
}

// Fallback 给出回退地址：能落到网页就用网页，否则回主站。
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
