// Package deeplink 解析深链并给出回退路径。
package deeplink

import (
	"fmt"
	"net/url"
	"strings"

	"gomobile/internal/model"
)

// Source 标注参数来源。合并优先级由来源决定，与传入顺序无关。
type Source string

const (
	// SourceLink 是本次深链携带的参数，代表用户这次点击的意图，优先级最高。
	SourceLink Source = "link"
	// SourceLaunch 是启动参数。推送冷启动时它可能带着上次残留的页面，
	// 只能在深链没有给值（缺失或空串）时填充，绝不允许覆盖深链意图。
	SourceLaunch Source = "launch"
)

// sep 分隔 key 里的来源标注与原始参数名。
const sep = ":"

// Tag 把来源写进参数名：page + SourceLink -> "link:page"。
// 已带标注的 key 原样返回，避免重复标注。
func Tag(src Source, key string) string {
	if _, _, tagged := splitTag(key); tagged {
		return key
	}
	return string(src) + sep + key
}

// Untag 拆掉来源标注，返回来源与原始参数名。
// 未标注的 key 视为来源不明，ok 为 false，原样作为 key 返回。
func Untag(tagged string) (src Source, key string, ok bool) {
	s, k, taggedOK := splitTag(tagged)
	if !taggedOK {
		return "", tagged, false
	}
	return s, k, true
}

// splitTag 只按第一个分隔符切分，原始参数名里即使含 ":" 也不破坏标注。
func splitTag(tagged string) (Source, string, bool) {
	s, k, ok := strings.Cut(tagged, sep)
	if !ok {
		return "", tagged, false
	}
	return Source(s), k, true
}

// tagAll 给一整组参数打上同一来源标注，空串值保留标注——
// "显式给了空值"与"根本没给"在合并时都走填充规则，但留痕能区分来源。
func tagAll(src Source, in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[Tag(src, k)] = v
	}
	return out
}

// Link 是解析后的深链。
type Link struct {
	Scheme string
	Host   string
	Path   string
	// Params 是去掉来源标注的原始深链参数，保持解析结果直观可读。
	Params map[string]string
	// TaggedParams 的 key 带来源标注（Tag 的产物），合并只能消费这一份，
	// 保证取值依据来源而不是 map 遍历顺序。
	TaggedParams map[string]string
	Fallback     string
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
	l := &Link{
		Scheme:       u.Scheme,
		Host:         u.Host,
		Path:         u.Path,
		Params:       map[string]string{},
		TaggedParams: map[string]string{},
	}
	for k, vs := range u.Query() {
		if len(vs) > 0 {
			l.Params[k] = vs[0]
			l.TaggedParams[Tag(SourceLink, k)] = vs[0]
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

// Merge 把带来源标注的启动参数并入深链。extra 的 key 必须先用 Tag 标注来源，
// 未标注的 key 会被拒绝（返回错误），防止裸参数绕过来源规则。
//
// 规则集合，规则数等于参数来源数：
//  1. 深链来源（SourceLink）给了非空值：深链胜出，启动参数即便非空也只是残留，不覆盖。
//  2. 深链缺失或给了空值：取启动来源（SourceLaunch）的非空值填充，空串不填。
func (l *Link) Merge(extra map[string]string) error {
	for k := range extra {
		if _, _, ok := Untag(k); !ok {
			return fmt.Errorf("%w: 未标注来源的参数 %q，先用 Tag 标注", model.ErrBadOption, k)
		}
	}
	merged, origin := MergeParams(appendTagged(l.TaggedParams, extra), SourceLink, SourceLaunch)
	// 重建标注表：同一原始参数名只保留实际胜出来源的那一份标注，
	// 否则残留的 launch:page 与新写入的 link:page 会在下次合并时互相干扰。
	l.TaggedParams = make(map[string]string, len(merged))
	for k, v := range merged {
		l.Params[k] = v
		l.TaggedParams[Tag(origin[k], k)] = v
	}
	return nil
}

// appendTagged 不改写入参地合并两份带标注参数。
func appendTagged(base, extra map[string]string) map[string]string {
	out := make(map[string]string, len(base)+len(extra))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// MergeParams 合并带来源标注的参数，按 sourceOrder 的来源优先级取值，
// 与 map 遍历顺序、参数插入顺序均无关。
//
// 每个来源对应一条规则：按 sourceOrder 依次找该来源的非空值，第一个非空值胜出；
// 所有来源都缺失或为空串时该 key 不出现在结果里。返回值：
//   - merged：去掉标注的最终参数；
//   - origin：每个最终参数实际取自哪个来源，供排查"值是谁给的"。
func MergeParams(tagged map[string]string, sourceOrder ...Source) (merged map[string]string, origin map[string]Source) {
	// 按原始参数名分组，组内保留每个来源的值。
	groups := map[string]map[Source]string{}
	for taggedKey, v := range tagged {
		src, key, ok := Untag(taggedKey)
		if !ok {
			continue // 防御：未标注参数不参与来源合并
		}
		if groups[key] == nil {
			groups[key] = map[Source]string{}
		}
		groups[key][src] = v
	}
	merged = map[string]string{}
	origin = map[string]Source{}
	for key, bySource := range groups {
		for _, src := range sourceOrder { // 规则数 == 来源数，逐条试
			if v := bySource[src]; v != "" {
				merged[key] = v
				origin[key] = src
				break
			}
		}
	}
	return merged, origin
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
