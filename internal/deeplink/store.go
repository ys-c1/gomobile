package deeplink

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gomobile/internal/model"
)

// Entry 是一条本地暂存的深链。
//
// 敏感与不敏感参数分两张表存放，各自带过期时间：
//   - Plain 与 Insensitive 不含隐私数据，过期由最短留存要求决定。
//   - Sensitive 可能为空（区间为空走降级时）；非空时受隐私上界约束。
//   - RefetchKeys 记录被降级丢弃的敏感参数名，回跳后据此重新拉取。
type Entry struct {
	ID          string
	Scheme      string
	Host        string
	Path        string
	Insensitive map[string]string
	Sensitive   map[string]string
	RefetchKeys []string

	plainExpireAt     time.Time
	sensitiveExpireAt time.Time // 零值表示没有敏感字段
}

// HasSensitive 表示暂存里是否真的落了敏感字段。
func (e *Entry) HasSensitive() bool { return !e.sensitiveExpireAt.IsZero() }

// NeedsRefetch 表示是否有敏感参数被降级丢弃、等待回跳后重新拉取。
func (e *Entry) NeedsRefetch() bool { return len(e.RefetchKeys) > 0 }

// Expired 判断暂存是否已过期。敏感字段单独计过期：即便敏感部分先失效，
// 路径与不敏感参数仍可用于回跳，只把敏感部分交给重新拉取。
func (e *Entry) Expired(now time.Time) bool {
	return now.After(e.plainExpireAt)
}

// SensitiveExpired 判断敏感字段是否已到隐私上界。
func (e *Entry) SensitiveExpired(now time.Time) bool {
	return e.HasSensitive() && now.After(e.sensitiveExpireAt)
}

// Missing 返回 refetch 中仍未补齐的参数名。
func (e *Entry) Missing(refetch map[string]string) []string {
	if len(e.RefetchKeys) == 0 {
		return nil
	}
	var miss []string
	for _, k := range e.RefetchKeys {
		if v, ok := refetch[k]; !ok || v == "" {
			miss = append(miss, k)
		}
	}
	return miss
}

// Store 是深链暂存器（内存实现，落地端应替换为加密本地存储，接口不变）。
type Store struct {
	mu         sync.Mutex
	seq        int64
	items      map[string]*Entry
	classifier *Classifier
	policy     RetentionPolicy
}

// NewStore 建暂存器。policy 不可行（MinRetention > PrivacyMax）时不报错，
// Stash 会自动走降级：敏感参数不落盘，仅留路径与不敏感参数。
func NewStore(policy RetentionPolicy, classifier *Classifier) (*Store, error) {
	if policy.MinRetention <= 0 || policy.PrivacyMax <= 0 {
		return nil, model.ErrBadOption
	}
	if classifier == nil {
		classifier = NewClassifier(nil)
	}
	return &Store{items: map[string]*Entry{}, classifier: classifier, policy: policy}, nil
}

// Stash 暂存一条深链，按敏感度切分并分别设过期。
// 可行区间非空时，敏感字段以隐私上界为 TTL 落盘；区间为空时降级，
// 敏感参数不落地、只记键名，回跳后由调用方按 RefetchKeys 重新拉取。
func (s *Store) Stash(l *Link, now time.Time) *Entry {
	insensitive, sensitive := s.classifier.Split(l.Params)

	e := &Entry{
		ID:          s.nextID(),
		Scheme:      l.Scheme,
		Host:        l.Host,
		Path:        l.Path,
		Insensitive: insensitive,
		Sensitive:   map[string]string{},
	}
	e.plainExpireAt = now.Add(s.policy.PlainTTL())

	if !s.policy.Feasible() {
		// 可行区间为空：敏感字段不落盘，只记键名。
		for k := range sensitive {
			e.RefetchKeys = append(e.RefetchKeys, k)
		}
	} else if len(sensitive) > 0 {
		e.Sensitive = sensitive
		e.sensitiveExpireAt = now.Add(s.policy.SensitiveTTL())
	}

	s.mu.Lock()
	s.items[e.ID] = e
	s.mu.Unlock()
	return e
}

// Take 取一条暂存。过期（含敏感字段先过期被清掉的情况）返回 nil,false；
// 命中即从暂存移除，暂存只服务于紧接着的一次回跳。
func (s *Store) Take(id string, now time.Time) (*Entry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.items[id]
	if !ok {
		return nil, false
	}
	delete(s.items, id)
	if e.Expired(now) {
		return nil, false
	}
	if e.SensitiveExpired(now) {
		// 隐私上界已到：敏感字段作废，转为重新拉取。
		for k := range e.Sensitive {
			e.RefetchKeys = append(e.RefetchKeys, k)
		}
		e.Sensitive = map[string]string{}
		e.sensitiveExpireAt = time.Time{}
	}
	return e, true
}

// Restore 把暂存条目与回跳后重新拉取的敏感参数重组成深链。
// refetch 须覆盖全部 RefetchKeys，否则返回错误并列出缺失键；
// refetch 中出现暂存未声明的键也拒绝，防止把无关参数注入深链。
func (s *Store) Restore(e *Entry, refetch map[string]string) (*Link, error) {
	if miss := e.Missing(refetch); len(miss) > 0 {
		return nil, missingKeysError(miss)
	}
	for k := range refetch {
		if !e.declared(k) {
			return nil, unknownKeyError(k)
		}
	}

	l := &Link{
		Scheme: e.Scheme,
		Host:   e.Host,
		Path:   e.Path,
		Params: map[string]string{},
	}
	for k, v := range e.Insensitive {
		l.Params[k] = v
	}
	for k, v := range e.Sensitive {
		l.Params[k] = v
	}
	for k, v := range refetch {
		l.Params[k] = v
	}
	l.Fallback = Fallback(l.Scheme, l.Host, l.Path)
	return l, nil
}

func (e *Entry) declared(key string) bool {
	if _, ok := e.Sensitive[key]; ok {
		return true
	}
	for _, k := range e.RefetchKeys {
		if k == key {
			return true
		}
	}
	return false
}

// GC 清掉所有已过期暂存，返回清理条数。
func (s *Store) GC(now time.Time) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for id, e := range s.items {
		if e.Expired(now) {
			delete(s.items, id)
			n++
		}
	}
	return n
}

// Len 返回当前暂存条数（含未过期与待 GC 的）。
func (s *Store) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.items)
}

func (s *Store) nextID() string {
	n := atomic.AddInt64(&s.seq, 1)
	return "d" + itoa(n)
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func missingKeysError(keys []string) error {
	return fmt.Errorf("%w: 回跳后仍缺少敏感参数 %s", model.ErrBadOption, strings.Join(keys, ","))
}

func unknownKeyError(key string) error {
	return fmt.Errorf("%w: refetch 含未声明参数 %s", model.ErrBadOption, key)
}
