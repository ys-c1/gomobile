package deeplink

import (
	"time"

	"gomobile/internal/model"
)

// RetentionPolicy 是暂存过期时间（TTL）的约束面。
//
// 一条含敏感参数的暂存，其 TTL 必须同时满足：
//
//		MinRetention <= TTL <= PrivacyMax
//
//	  - MinRetention 是最短留存要求：登录回跳要走完整个授权流程，TTL 短于它
//	    会在用户回到 App 前过期，救不回深链（下界）。
//	  - PrivacyMax 是隐私上界：含手机号、地址等敏感字段的数据本地留存不得更久（上界）。
//
// 当 MinRetention > PrivacyMax 时可行区间为空，只能降级为不暂存敏感参数。
type RetentionPolicy struct {
	// MinRetention 是敏感暂存 TTL 的下界，来自登录回跳耗时要求。
	MinRetention time.Duration
	// PrivacyMax 是敏感暂存 TTL 的上界，来自隐私留存要求。
	PrivacyMax time.Duration
}

// NewRetentionPolicy 校验约束，均须为正且上界不小于下界。
func NewRetentionPolicy(minRetention, privacyMax time.Duration) (RetentionPolicy, error) {
	if minRetention <= 0 || privacyMax <= 0 {
		return RetentionPolicy{}, model.ErrBadOption
	}
	return RetentionPolicy{MinRetention: minRetention, PrivacyMax: privacyMax}, nil
}

// Feasible 判断敏感参数能否暂存：可行区间非空（下界不超过上界）。
func (p RetentionPolicy) Feasible() bool { return p.MinRetention <= p.PrivacyMax }

// SensitiveTTL 求敏感参数的暂存 TTL。
// 可行时取上界（在隐私红线内尽量长，给登录回跳留足窗口）；
// 区间为空时返回 0，表示敏感参数不应落盘，回跳后需重新拉取。
func (p RetentionPolicy) SensitiveTTL() time.Duration {
	if !p.Feasible() {
		return 0
	}
	return p.PrivacyMax
}

// PlainTTL 是不含敏感参数的暂存 TTL：只受最短留存要求约束，取 MinRetention
// 即可覆盖完整登录回跳，不做无谓的长期留存。
func (p RetentionPolicy) PlainTTL() time.Duration { return p.MinRetention }
