package deeplink

import (
	"regexp"
	"strings"
)

// Sensitivity 是参数敏感度分级。
type Sensitivity int

const (
	// Insensitive 是不敏感参数，可随路径长期暂存。
	Insensitive Sensitivity = iota
	// Sensitive 是敏感参数（手机号、地址、定位等），受隐私留存上界约束。
	Sensitive
)

// String 便于日志。
func (s Sensitivity) String() string {
	if s == Sensitive {
		return "sensitive"
	}
	return "insensitive"
}

// DefaultSensitiveKeys 是默认的敏感参数名，按小写匹配，命中子串即敏感。
// 覆盖两类隐私数据：手机号类与地址/定位类。
var DefaultSensitiveKeys = []string{
	"phone", "mobile", "tel", "msisdn",
	"addr", "address", "location", "geo", "lat", "lon", "lng", "coord",
}

var phoneRE = regexp.MustCompile(`^1[3-9]\d{9}$`)

// Classifier 按参数名与参数值切分敏感度。
// 规则：参数名命中敏感词，或参数值本身是手机号，即判敏感。
type Classifier struct {
	keys []string
}

// NewClassifier 建分级器；传 nil 用默认敏感词。
func NewClassifier(sensitiveKeys []string) *Classifier {
	if len(sensitiveKeys) == 0 {
		sensitiveKeys = DefaultSensitiveKeys
	}
	c := &Classifier{keys: make([]string, len(sensitiveKeys))}
	for i, k := range sensitiveKeys {
		c.keys[i] = strings.ToLower(strings.TrimSpace(k))
	}
	return c
}

// Classify 判单个参数的敏感度。
func (c *Classifier) Classify(key, value string) Sensitivity {
	lk := strings.ToLower(key)
	for _, sk := range c.keys {
		if sk != "" && strings.Contains(lk, sk) {
			return Sensitive
		}
	}
	// 参数名不命中时兜底看值：去掉空格与连字符后是手机号也算敏感。
	digits := strings.ReplaceAll(strings.ReplaceAll(value, " ", ""), "-", "")
	if phoneRE.MatchString(digits) {
		return Sensitive
	}
	return Insensitive
}

// Split 把一组参数切成敏感与不敏感两张表。
func (c *Classifier) Split(params map[string]string) (insensitive, sensitive map[string]string) {
	insensitive = map[string]string{}
	sensitive = map[string]string{}
	for k, v := range params {
		if c.Classify(k, v) == Sensitive {
			sensitive[k] = v
		} else {
			insensitive[k] = v
		}
	}
	return insensitive, sensitive
}
