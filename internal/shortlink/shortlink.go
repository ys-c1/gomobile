// Package shortlink 把超长深链参数外置成短链，带强制过期。
// 旧链接到期即不可解析，避免历史链接永久可还原。
package shortlink

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"time"

	"gomobile/internal/model"
)

// 服务自身的边界参数。
const (
	// MaxTTL 是单条短链允许的最长有效期，默认 TTL 之外的上限。
	MaxTTL = 30 * 24 * time.Hour
	// DefaultTTL 是调用方不指定时采用的有效期。
	DefaultTTL = 72 * time.Hour
	// TokenLen 是短码字节数；base62 每字节 62 种取值，8 位约 2.18e14 空间。
	TokenLen = 8
	// MaxResolveAttempts 是撞码重试次数。
	MaxResolveAttempts = 3
)

// ErrNotFound 表示短码不存在或已过期（对外不区分，避免探测存量）。
var ErrNotFound = errors.New("短链不存在或已过期")

// Entry 是一条短链记录。
type Entry struct {
	Token   string
	Target  string
	Expires time.Time
}

// Alive 判断记录在 now 时刻是否仍在有效期。
func (e Entry) Alive(now time.Time) bool { return now.Before(e.Expires) }

// Store 是短链存储抽象，方便替换成 Redis/数据库实现。
type Store interface {
	// Put 写入一条记录，ttl 必须为正。
	Put(ctx context.Context, e Entry, ttl time.Duration) error
	// Get 取回记录；不存在或已过期都返回 ErrNotFound。
	Get(ctx context.Context, token string) (Entry, error)
	// Del 删除记录。
	Del(ctx context.Context, token string) error
}

// Service 在 Store 之上提供短链的生成与解析，强制 TTL。
type Service struct {
	store    Store
	baseURL  string
	maxBytes int
	now      func() time.Time
}

// Option 调整 Service 的可选行为。
type Option func(*Service)

// WithClock 注入时钟，测试与演示用。
func WithClock(clock func() time.Time) Option {
	return func(s *Service) {
		if clock != nil {
			s.now = clock
		}
	}
}

// New 建服务。baseURL 是短链域名前缀（如 https://s.ex.co/），maxBytes 是允许外置的最大参数体量。
func New(store Store, baseURL string, maxBytes int, opts ...Option) (*Service, error) {
	if store == nil || baseURL == "" || maxBytes <= 0 {
		return nil, model.ErrBadOption
	}
	if !strings.HasSuffix(baseURL, "/") {
		baseURL += "/"
	}
	s := &Service{store: store, baseURL: baseURL, maxBytes: maxBytes, now: time.Now}
	for _, opt := range opts {
		opt(s)
	}
	return s, nil
}

// SetClock 注入时钟，仅测试用。
func (s *Service) SetClock(clock func() time.Time) {
	if clock != nil {
		s.now = clock
	}
}

// Shorten 把 target 外置成短链。ttl<=0 用默认值，超过 MaxTTL 截断到 MaxTTL；
// target 超过容量直接拒绝。返回的短链长度必须落在深链可靠长度内。
func (s *Service) Shorten(ctx context.Context, target string, ttl time.Duration) (string, error) {
	if len(target) == 0 || len(target) > s.maxBytes {
		return "", model.ErrBadOption
	}
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	if ttl > MaxTTL {
		ttl = MaxTTL
	}
	for attempt := 0; attempt < MaxResolveAttempts; attempt++ {
		token, err := newToken(TokenLen)
		if err != nil {
			return "", err
		}
		e := Entry{Token: token, Target: target, Expires: s.now().Add(ttl)}
		if err := s.store.Put(ctx, e, ttl); err != nil {
			if errors.Is(err, ErrTokenExists) {
				continue
			}
			return "", err
		}
		return s.baseURL + token, nil
	}
	return "", errors.New("短码冲突过多，请重试")
}

// Resolve 解析短链：取末段短码，过期或不存在一律 ErrNotFound，
// 保证到期后的旧链接永久不可解析。
func (s *Service) Resolve(ctx context.Context, link string) (Entry, error) {
	token := link
	if i := strings.LastIndex(link, "/"); i >= 0 {
		token = link[i+1:]
	}
	if token == "" {
		return Entry{}, model.ErrBadOption
	}
	e, err := s.store.Get(ctx, token)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return Entry{}, ErrNotFound
		}
		return Entry{}, err
	}
	if !e.Alive(s.now()) {
		_ = s.store.Del(ctx, token)
		return Entry{}, ErrNotFound
	}
	return e, nil
}

// newToken 用密码学随机源生成 base62 短码。
func newToken(n int) (string, error) {
	const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	for i, b := range buf {
		buf[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(buf), nil
}
