// Package stack 管页面栈：同一路由且关键参数相同的页面在栈内复用，
// 返回时释放参数，并保留来源深链以便反查。
package stack

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"

	"gomobile/internal/deeplink"
	"gomobile/internal/model"
)

// ErrEmptyStack 表示栈内没有可返回的页面。
var ErrEmptyStack = errors.New("页面栈为空")

// Rules 声明复用判定字段集合。字段集合应恰好等于能区分页面实例的参数：
// 多一个会把同一页面拆成多个，少一个会把不同页面误合并。
// Prefixes 按路径前缀配置，最长前缀优先；Default 用于没有匹配前缀的路径。
// Default 必须给出，否则未匹配的路径会退化成只比路径。
type Rules struct {
	Prefixes map[string][]string
	Default  []string
}

// KeyParams 返回该路径的判定字段，最长前缀优先。
func (r Rules) KeyParams(path string) []string {
	best := -1
	var out []string
	for prefix, fields := range r.Prefixes {
		if strings.HasPrefix(path, prefix) && len(prefix) > best {
			best = len(prefix)
			out = fields
		}
	}
	if best < 0 {
		return r.Default
	}
	return out
}

// Page 是栈里的一页。
type Page struct {
	ID     string
	Host   string
	Path   string
	Key    string // 复用判定键：路由加关键参数
	Source string // 最近一次打开或复用它的来源深链
	Origin string // 首次创建它的来源深链

	params *paramSet
}

// Params 返回页面当前启动参数的副本；页面返回后为空。
func (p *Page) Params() map[string]string {
	if p == nil || p.params == nil {
		return map[string]string{}
	}
	return cloneParams(p.params.values)
}

// paramSet 是共享的参数集合；参数完全相同的多个页面共用一个集合，
// 按引用计数释放，最后一个页面返回时才真正清理。
type paramSet struct {
	key    string
	values map[string]string
	refs   int
}

type paramPool struct {
	mu   sync.Mutex
	sets map[string]*paramSet
}

func newParamPool() *paramPool { return &paramPool{sets: map[string]*paramSet{}} }

// acquire 取得参数集合的引用，参数相同则复用同一个集合。
func (p *paramPool) acquire(values map[string]string) *paramSet {
	key := canonicalParams(values)
	p.mu.Lock()
	defer p.mu.Unlock()
	set := p.sets[key]
	if set == nil {
		set = &paramSet{key: key, values: cloneParams(values)}
		p.sets[key] = set
	}
	set.refs++
	return set
}

// release 归还一个引用；归零时从池中删除，避免泄漏。
func (p *paramPool) release(set *paramSet) {
	if set == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	set.refs--
	if set.refs <= 0 {
		delete(p.sets, set.key)
	}
}

func (p *paramPool) size() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.sets)
}

func (p *paramPool) refs() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, set := range p.sets {
		n += set.refs
	}
	return n
}

// Stack 是页面栈。
type Stack struct {
	mu      sync.Mutex
	rules   Rules
	pool    *paramPool
	pages   []*Page
	seq     int
	sources map[string]string // 页面 ID 到最近来源深链，页面返回时移除
}

// New 建页面栈。rules 必须为每个路由前缀声明恰好能区分页面实例的判定字段；
// 漏配会退化成只比路径，造成误合并。
func New(rules Rules) (*Stack, error) {
	if err := rules.validate(); err != nil {
		return nil, err
	}
	return &Stack{rules: rules, pool: newParamPool(), sources: map[string]string{}}, nil
}

func (r Rules) validate() error {
	// Default 必须给出：没有匹配前缀的路径若退化到只比路径，就是误合并的来源。
	if len(r.Default) == 0 {
		return fmt.Errorf("%w: 默认判定字段不能为空，只比路径会误合并", model.ErrBadOption)
	}
	for prefix, fields := range r.Prefixes {
		if prefix == "" {
			return fmt.Errorf("%w: 空前缀", model.ErrBadOption)
		}
		if err := validFields(fields); err != nil {
			return fmt.Errorf("%w: 前缀 %q %v", model.ErrBadOption, prefix, err)
		}
	}
	if err := validFields(r.Default); err != nil {
		return fmt.Errorf("%w: 默认规则 %v", model.ErrBadOption, err)
	}
	return nil
}

func validFields(fields []string) error {
	if len(fields) == 0 {
		return errors.New("判定字段不能为空")
	}
	seen := map[string]bool{}
	for _, f := range fields {
		if f == "" {
			return errors.New("判定字段不能为空字符串")
		}
		if seen[f] {
			return fmt.Errorf("判定字段 %q 重复", f)
		}
		seen[f] = true
	}
	return nil
}

// Open 打开一条深链。栈内已有路由与关键参数都相同的页面时复用并置顶，
// 否则压入新页面。reused 表示是否命中了栈内复用。
func (s *Stack) Open(raw string) (page *Page, reused bool, err error) {
	l, err := deeplink.Parse(raw)
	if err != nil {
		return nil, false, err
	}
	key := instanceKey(l, s.rules.KeyParams(l.Path))
	params := s.pool.acquire(l.Params)

	s.mu.Lock()
	defer s.mu.Unlock()

	for i := len(s.pages) - 1; i >= 0; i-- {
		p := s.pages[i]
		if p.Key != key {
			continue
		}
		s.pool.release(p.params)
		p.params = params
		p.Source = raw
		// 复用时页面可能不在栈顶：截断会改动切片底层数组，先复制剩余部分，
		// 避免外部拿到的旧切片视图被覆盖。
		rest := make([]*Page, 0, len(s.pages)-1)
		rest = append(rest, s.pages[:i]...)
		rest = append(rest, s.pages[i+1:]...)
		rest = append(rest, p)
		s.pages = rest
		s.sources[p.ID] = raw
		return p, true, nil
	}

	s.seq++
	p := &Page{ID: fmt.Sprintf("p%d", s.seq), Host: l.Host, Path: l.Path, Key: key,
		Source: raw, Origin: raw, params: params}
	s.pages = append(s.pages, p)
	s.sources[p.ID] = raw
	return p, false, nil
}

// Back 返回并移除栈顶页面。参数在此按引用计数释放，页面对象上的参数被清空，
// 避免下次点同类链接命中旧实例。
func (s *Stack) Back() (*Page, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pages) == 0 {
		return nil, ErrEmptyStack
	}
	p := s.pages[len(s.pages)-1]
	s.pages = s.pages[:len(s.pages)-1]
	s.pool.release(p.params)
	p.params = nil
	// 页面离开栈后不再参与反查，避免来源记录无限增长；返回的页面对象
	// 仍带着 Source 与 Origin。
	delete(s.sources, p.ID)
	return p, nil
}

// SourceOf 按页面 ID 反查最后打开它的来源深链；页面返回后不再保留该记录，
// 调用方可改用 Back 返回的 Page.Source。
func (s *Stack) SourceOf(id string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, ok := s.sources[id]
	return raw, ok
}

// Top 返回栈顶页面，空栈返回 nil。
func (s *Stack) Top() *Page {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pages) == 0 {
		return nil
	}
	return s.pages[len(s.pages)-1]
}

// Depth 返回栈深。
func (s *Stack) Depth() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pages)
}

// instanceKey 用路由与判定字段拼出复用键，其余参数（如来源、渠道）不参与。
// 判定字段在链接里缺失时记为空值，与值为空串的参数同键。
func instanceKey(l *deeplink.Link, fields []string) string {
	q := url.Values{}
	for _, f := range fields {
		q.Set(f, l.Params[f])
	}
	base := l.Host + "\x00" + l.Path
	if enc := q.Encode(); enc != "" {
		return base + "?" + enc
	}
	return base
}

func canonicalParams(values map[string]string) string {
	if len(values) == 0 {
		return ""
	}
	v := url.Values{}
	for k, val := range values {
		v.Set(k, val)
	}
	return v.Encode()
}

func cloneParams(values map[string]string) map[string]string {
	cp := make(map[string]string, len(values))
	for k, v := range values {
		cp[k] = v
	}
	return cp
}
