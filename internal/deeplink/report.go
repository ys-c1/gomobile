package deeplink

import (
	"bytes"
	"encoding/json"
	"html/template"
	"strconv"
	"strings"
	"time"
)

// ReportData 是截断标定报告的全部输入。TTL 由调用方从短链包注入，避免反向依赖。
type ReportData struct {
	GeneratedAt  time.Time
	Profile      Profile
	Observations []Observation
	ReliableLen  int
	MinCut       int
	MaxCut       int
	MaxPayload   int
	ExternalLo   int
	ExternalHi   int
	DefaultTTL   time.Duration
	MaxTTL       time.Duration
}

type reportPoint struct {
	Length    int     `json:"length"`
	Theory    float64 `json:"theory"`
	Empirical float64 `json:"empirical"`
}

type reportView struct {
	GeneratedAt  string        `json:"generatedAt"`
	Devices      int           `json:"devices"`
	MinCut       int           `json:"minCut"`
	MaxCut       int           `json:"maxCut"`
	ReliableLen  int           `json:"reliableLen"`
	MaxPayload   int           `json:"maxPayload"`
	ExternalLo   int           `json:"externalLo"`
	ExternalHi   int           `json:"externalHi"`
	DefaultTTLH  float64       `json:"defaultTtlHours"`
	MaxTTLDays   float64       `json:"maxTtlDays"`
	Points       []reportPoint `json:"points"`
	ReliableLenT int           `json:"-"`
	MaxPayloadT  int           `json:"-"`
	ExternalLoT  int           `json:"-"`
	ExternalHiT  int           `json:"-"`
	MinCutT      int           `json:"-"`
	MaxCutT      int           `json:"-"`
	DefaultTTLS  string        `json:"-"`
	MaxTTLS      string        `json:"-"`
	GeneratedS   string        `json:"-"`
	DevicesT     int           `json:"-"`
}

// RenderReportHTML 渲染自包含报告页：数据内嵌、无外部依赖，明暗双主题。
func RenderReportHTML(d ReportData) (string, error) {
	v := reportView{
		GeneratedAt:  d.GeneratedAt.Format("2006-01-02 15:04:05 MST"),
		Devices:      d.Profile.Devices,
		MinCut:       d.MinCut,
		MaxCut:       d.MaxCut,
		ReliableLen:  d.ReliableLen,
		MaxPayload:   d.MaxPayload,
		ExternalLo:   d.ExternalLo,
		ExternalHi:   d.ExternalHi,
		DefaultTTLH:  d.DefaultTTL.Hours(),
		MaxTTLDays:   d.MaxTTL.Hours() / 24,
		Points:       make([]reportPoint, 0, len(d.Observations)),
		ReliableLenT: d.ReliableLen,
		MaxPayloadT:  d.MaxPayload,
		ExternalLoT:  d.ExternalLo,
		ExternalHiT:  d.ExternalHi,
		MinCutT:      d.MinCut,
		MaxCutT:      d.MaxCut,
		DefaultTTLS:  durationCN(d.DefaultTTL),
		MaxTTLS:      durationCN(d.MaxTTL),
		GeneratedS:   d.GeneratedAt.Format("2006-01-02 15:04:05 MST"),
		DevicesT:     d.Profile.Devices,
	}
	for _, o := range d.Observations {
		v.Points = append(v.Points, reportPoint{Length: o.Length, Theory: o.Theory, Empirical: o.Empirical})
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	// 防止 "</script>" 提前闭合脚本块。
	safe := template.JS(strings.ReplaceAll(string(raw), "<", `<`))

	t := template.Must(template.New("report").Funcs(template.FuncMap{
		"comma": func(n int) string {
			s := strconv.Itoa(n)
			if len(s) <= 3 {
				return s
			}
			var b strings.Builder
			head := len(s) % 3
			if head > 0 {
				b.WriteString(s[:head])
				if len(s) > head {
					b.WriteByte(',')
				}
			}
			for i := head; i < len(s); i += 3 {
				b.WriteString(s[i : i+3])
				if i+3 < len(s) {
					b.WriteByte(',')
				}
			}
			return b.String()
		},
	}).Parse(reportHTML))
	var buf bytes.Buffer
	if err := t.Execute(&buf, map[string]any{"DataJSON": safe, "V": v}); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func durationCN(d time.Duration) string {
	hours := int(d.Hours())
	if hours >= 24 && hours%24 == 0 {
		return strconv.Itoa(hours/24) + " 天"
	}
	return strconv.Itoa(hours) + " 小时"
}
