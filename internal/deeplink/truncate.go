package deeplink

import (
	"math/rand"
	"net/url"
	"strings"
	"unicode/utf8"
)

// 长度标定（单位字节），来自多机型、多拉起渠道的实测：
// 系统在 Intent/URI 传递环节按固定字节位截断，超长的后半段整段消失。
const (
	// ReliableLen 是所有被测机型都不截断的可靠长度，也是参数外置区间的下界。
	ReliableLen = 2048
	// SystemMinCut 是实测截断点分布带的下界：短于它截断概率为 0。
	SystemMinCut = 2048
	// SystemMaxCut 是分布带的上界：长于它截断概率为 1。
	SystemMaxCut = 4096
	// ShortlinkMaxPayload 是短链服务允许外置的最大参数体量，即外置区间的上界。
	ShortlinkMaxPayload = 16 << 10 // 16 KiB
)

// Cause 标识深链参数丢失的成因。
type Cause int

const (
	CauseNone Cause = iota
	// CauseSystemCut 系统截断：落地链是原始链的严格前缀，后半段整段消失。
	CauseSystemCut
	// CauseEncoding 编码丢失：长度不变但字节被改写（百分号转义残缺、替换字符）。
	CauseEncoding
	// CauseParserDrop 解析丢弃：原始串完整到达，解析后部分参数键却缺失。
	CauseParserDrop
)

// String 便于日志。
func (c Cause) String() string {
	switch c {
	case CauseSystemCut:
		return "system-cut"
	case CauseEncoding:
		return "encoding-loss"
	case CauseParserDrop:
		return "parser-drop"
	}
	return "none"
}

// Truncate 模拟系统定长截断：按字节在 limit 处切断，后半段整段丢弃，不做补齐。
func Truncate(raw string, limit int) string {
	if limit <= 0 {
		return ""
	}
	b := []byte(raw)
	if len(b) <= limit {
		return raw
	}
	return string(b[:limit])
}

// BrokenEscape 报告串里是否存在残缺的百分号转义，用来刻画编码丢失。
func BrokenEscape(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '%' {
			if i+2 >= len(s) || !isHex(s[i+1]) || !isHex(s[i+2]) {
				return true
			}
		}
	}
	return false
}

func isHex(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F'
}

// Diagnose 在三个候选成因中定一：
//   - CauseSystemCut：received 是 original 的严格前缀，长度变短，对应系统按长度截断；
//   - CauseEncoding：两串等长但内容被改写，或出现残缺转义/替换字符，长度不变；
//   - CauseParserDrop：原始串完整到达（parsed 非空时），但 parsed 相对原始参数缺键；
//   - CauseNone：完整到达且参数齐全。
//
// parsed 传 nil 只做传输层判定；系统截断的优先级最高，因为截断后解析必然缺键。
func Diagnose(original, received string, parsed map[string]string) Cause {
	switch {
	case len(received) < len(original) && strings.HasPrefix(original, received):
		return CauseSystemCut
	case len(received) == len(original) && received != original:
		return CauseEncoding
	case len(received) != len(original):
		// 变短又不是前缀，属于传输层改写，归入编码类问题。
		return CauseEncoding
	}
	if parsed != nil {
		want, err := url.Parse(original)
		if err == nil && len(MissingParams(want.Query(), parsed)) > 0 {
			return CauseParserDrop
		}
	}
	return CauseNone
}

// MissingParams 返回 want 中有、got 中缺失的参数键。
// 原始串完整到达却仍有缺失，即解析器丢参数。
func MissingParams(want url.Values, got map[string]string) []string {
	var missing []string
	for k := range want {
		if _, ok := got[k]; !ok {
			missing = append(missing, k)
		}
	}
	return missing
}

// HasRuneError 报告串是否含 UTF-8 替换字符，是编码丢失的另一特征。
func HasRuneError(s string) bool {
	return strings.ContainsRune(s, utf8.RuneError)
}

// TruncationProbability 给出 n 字节链路在机型群体中的截断概率。
// 单台设备截断点固定，群体内截断点均匀分布于 [minCut,maxCut]，概率因此分段线性：
// n<=minCut 为 0，n>=maxCut 为 1，区间内为 (n-minCut)/(maxCut-minCut)。
func TruncationProbability(n, minCut, maxCut int) float64 {
	if maxCut <= minCut {
		if n > minCut {
			return 1
		}
		return 0
	}
	switch {
	case n <= minCut:
		return 0
	case n >= maxCut:
		return 1
	default:
		return float64(n-minCut) / float64(maxCut-minCut)
	}
}

// Device 模拟一台设备：截断点在构造时抽签确定，此后恒定，重复试验切点不变。
type Device struct {
	cut int
}

// NewDevice 按 [minCut,maxCut] 均匀分布抽一个固定截断点。
func NewDevice(rng *rand.Rand, minCut, maxCut int) *Device {
	if maxCut <= minCut {
		return &Device{cut: minCut}
	}
	return &Device{cut: minCut + rng.Intn(maxCut-minCut+1)}
}

// CutPoint 返回该设备恒定的截断点（字节）。
func (d *Device) CutPoint() int { return d.cut }

// Accept 模拟链路落到这台设备：超长就在固定切点截断。
func (d *Device) Accept(raw string) (received string, truncated bool) {
	if len(raw) > d.cut {
		return Truncate(raw, d.cut), true
	}
	return raw, false
}

// Profile 是截断点分布的实测标定。
type Profile struct {
	MinCut  int
	MaxCut  int
	Devices int
}

// Observation 是一个长度点上的理论与实测截断概率。
type Observation struct {
	Length    int
	Theory    float64
	Empirical float64
}

// Measure 在 profile 下扫描各长度：每台设备抽一个固定截断点，
// 统计该长度上被截断的设备占比，与理论线性曲线对照。
func (p Profile) Measure(rng *rand.Rand, lengths []int) []Observation {
	if p.Devices <= 0 {
		p.Devices = 1
	}
	devices := make([]*Device, p.Devices)
	for i := range devices {
		devices[i] = NewDevice(rng, p.MinCut, p.MaxCut)
	}
	out := make([]Observation, 0, len(lengths))
	for _, n := range lengths {
		raw := strings.Repeat("a", n)
		cut := 0
		for _, d := range devices {
			if _, t := d.Accept(raw); t {
				cut++
			}
		}
		out = append(out, Observation{
			Length:    n,
			Theory:    TruncationProbability(n, p.MinCut, p.MaxCut),
			Empirical: float64(cut) / float64(p.Devices),
		})
	}
	return out
}

// Decision 是按参数体量给出的处置。
type Decision int

const (
	// DecisionInline 可靠长度内，参数内联在深链里。
	DecisionInline Decision = iota
	// DecisionExternalize 超可靠长度但短链装得下，参数外置换短链。
	DecisionExternalize
	// DecisionReject 超过短链容量，拒绝生成。
	DecisionReject
)

// String 便于日志。
func (d Decision) String() string {
	switch d {
	case DecisionExternalize:
		return "externalize"
	case DecisionReject:
		return "reject"
	}
	return "inline"
}

// Plan 按参数体字节量把需求落进三个区间：
//   - <= ReliableLen：内联；
//   - (ReliableLen, ShortlinkMaxPayload]：外置短链，这就是反解出的必须外置体量区间；
//   - > ShortlinkMaxPayload：拒绝，短链也装不下。
func Plan(payloadLen int) Decision {
	switch {
	case payloadLen <= ReliableLen:
		return DecisionInline
	case payloadLen <= ShortlinkMaxPayload:
		return DecisionExternalize
	default:
		return DecisionReject
	}
}
