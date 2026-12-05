// Package api 里深链与短链能力的对外封装。
package api

import (
	"context"
	"math/rand"
	"time"

	"gomobile/internal/deeplink"
	"gomobile/internal/shortlink"
)

// 深链类型别名与常量。
type (
	// DeepLink 是解析后的深链。
	DeepLink = deeplink.Link
	// TruncationCause 是参数丢失成因。
	TruncationCause = deeplink.Cause
	// TruncationDecision 是按参数体量给出的处置。
	TruncationDecision = deeplink.Decision
	// TruncationProfile 是截断点分布标定。
	TruncationProfile = deeplink.Profile
	// TruncationObservation 是一个长度点上的理论与实测概率。
	TruncationObservation = deeplink.Observation
)

const (
	// DeepLinkReliableLen 可靠长度（字节），外置区间下界。
	DeepLinkReliableLen = deeplink.ReliableLen
	// DeepLinkMaxPayload 短链容量（字节），外置区间上界。
	DeepLinkMaxPayload = deeplink.ShortlinkMaxPayload

	CauseNone       = deeplink.CauseNone
	CauseSystemCut  = deeplink.CauseSystemCut
	CauseEncoding   = deeplink.CauseEncoding
	CauseParserDrop = deeplink.CauseParserDrop

	DecisionInline      = deeplink.DecisionInline
	DecisionExternalize = deeplink.DecisionExternalize
	DecisionReject      = deeplink.DecisionReject
)

// ParseDeepLink 解析深链，scheme 或 host 缺失时报错。
func ParseDeepLink(raw string) (*DeepLink, error) { return deeplink.Parse(raw) }

// DiagnoseDeepLink 在系统截断 / 编码丢失 / 解析丢弃三个成因中定一。
// parsed 传 nil 只做传输层判定。
func DiagnoseDeepLink(original, received string, parsed map[string]string) TruncationCause {
	return deeplink.Diagnose(original, received, parsed)
}

// TruncationProbability 返回 n 字节链路在机型群体中的截断概率。
func TruncationProbability(n int) float64 {
	return deeplink.TruncationProbability(n, deeplink.SystemMinCut, deeplink.SystemMaxCut)
}

// PlanPayload 按参数体量决定内联 / 外置 / 拒绝。
func PlanPayload(payloadLen int) TruncationDecision { return deeplink.Plan(payloadLen) }

// MeasureTruncation 扫描各长度的理论与实测截断概率，devices 为模拟设备数。
func MeasureTruncation(devices int, lengths []int) []TruncationObservation {
	p := deeplink.Profile{
		MinCut:  deeplink.SystemMinCut,
		MaxCut:  deeplink.SystemMaxCut,
		Devices: devices,
	}
	return p.Measure(rand.New(rand.NewSource(time.Now().UnixNano())), lengths)
}

// 短链类型别名。
type (
	// ShortLinkService 把超长参数外置换短链，强制 TTL。
	ShortLinkService = shortlink.Service
	// ShortLinkStore 是短链存储抽象。
	ShortLinkStore = shortlink.Store
	// ShortLinkEntry 是一条短链记录。
	ShortLinkEntry = shortlink.Entry
	// ShortLinkMemStore 是进程内内存存储。
	ShortLinkMemStore = shortlink.MemStore
)

// 短链错误透传。
var (
	ErrShortLinkNotFound = shortlink.ErrNotFound
)

// NewShortLinkMemStore 建内存短链存储。
func NewShortLinkMemStore() *ShortLinkMemStore { return shortlink.NewMemStore() }

// NewShortLinkService 建短链服务：baseURL 为短链域名，maxBytes<=0 时取深链包容量上界。
func NewShortLinkService(store ShortLinkStore, baseURL string, maxBytes int) (*ShortLinkService, error) {
	if maxBytes <= 0 {
		maxBytes = deeplink.ShortlinkMaxPayload
	}
	return shortlink.New(store, baseURL, maxBytes)
}

// Shorten 外置 target 为短链；ttlSeconds<=0 用默认 TTL。
func Shorten(ctx context.Context, svc *ShortLinkService, target string, ttlSeconds int64) (string, error) {
	return svc.Shorten(ctx, target, time.Duration(ttlSeconds)*time.Second)
}

// ResolveShortLink 解析短链，过期或不存在返回 ErrShortLinkNotFound。
func ResolveShortLink(ctx context.Context, svc *ShortLinkService, link string) (ShortLinkEntry, error) {
	return svc.Resolve(ctx, link)
}
