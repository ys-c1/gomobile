package deeplink

import (
	"math/rand"
	"net/url"
	"testing"
)

func TestTruncateFixedPoint(t *testing.T) {
	raw := "app://shop/item/42?a=1&b=2&c=3&d=4"
	got := Truncate(raw, 20)
	if len(got) != 20 || raw[:20] != got {
		t.Fatalf("应在固定字节位截断，got=%q", got)
	}
	// 同一切点重复试验结果一致：系统切点固定。
	if Truncate(raw, 20) != got {
		t.Fatal("同长度重复截断结果必须一致")
	}
	if Truncate(raw, len(raw)+10) != raw {
		t.Fatal("未超长不应截断")
	}
}

func TestDiagnoseSeparatesThreeCauses(t *testing.T) {
	original := "app://shop/item?a=1&b=2&c=3&payload=" + repeat("x", 40)

	// 候选一：系统截断 —— 严格前缀，后半段整段消失。
	cut := Truncate(original, 30)
	if got := Diagnose(original, cut, nil); got != CauseSystemCut {
		t.Fatalf("前缀截断应判系统截断，got=%s", got)
	}

	// 候选二：编码丢失 —— 等长但字节被改写（残缺转义），长度不变是它与系统截断的分界。
	encoded := original[:len(original)-2] + "%2"
	if len(encoded) != len(original) {
		t.Fatalf("编码用例需等长，%d != %d", len(encoded), len(original))
	}
	if got := Diagnose(original, encoded, nil); got != CauseEncoding {
		t.Fatalf("等长改写应判编码丢失，got=%s", got)
	}
	if !BrokenEscape(encoded) {
		t.Fatal("残缺百分号转义应被识别")
	}

	// 候选三：解析丢弃 —— 原始串完整到达，解析后缺键。
	parsed := map[string]string{"a": "1", "b": "2"}
	if got := Diagnose(original, original, parsed); got != CauseParserDrop {
		t.Fatalf("完整到达却缺键应判解析丢弃，got=%s", got)
	}

	// 完整且参数齐全。
	u, err := url.Parse(original)
	if err != nil {
		t.Fatal(err)
	}
	full := map[string]string{}
	for k, vs := range u.Query() {
		full[k] = vs[0]
	}
	if got := Diagnose(original, original, full); got != CauseNone {
		t.Fatalf("完整链路应判 none，got=%s", got)
	}
}

func TestTruncationProbabilityPiecewiseLinear(t *testing.T) {
	min, max := 2048, 4096
	cases := []struct {
		n    int
		want float64
	}{
		{1024, 0},   // 可靠长度内
		{2048, 0},   // 下界恰好 0
		{3072, 0.5}, // 带中点
		{4096, 1},   // 上界恰好 1
		{8192, 1},   // 上界之外恒为 1
	}
	for _, c := range cases {
		if got := TruncationProbability(c.n, min, max); got != c.want {
			t.Fatalf("n=%d 概率=%v，want %v", c.n, got, c.want)
		}
	}
}

func TestDeviceCutPointIsStable(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	d := NewDevice(rng, SystemMinCut, SystemMaxCut)
	if d.CutPoint() < SystemMinCut || d.CutPoint() > SystemMaxCut {
		t.Fatalf("切点越界：%d", d.CutPoint())
	}
	raw := repeat("z", SystemMaxCut+100)
	first, truncated := d.Accept(raw)
	if !truncated || len(first) != d.CutPoint() {
		t.Fatal("超长应在固定切点截断")
	}
	// 同一设备多次试验切点不变。
	for i := 0; i < 5; i++ {
		again, _ := d.Accept(raw)
		if again != first {
			t.Fatal("单台设备切点必须固定")
		}
	}
	short, tr := d.Accept(repeat("z", 10))
	if tr || short == "" {
		t.Fatal("短链不应截断")
	}
}

func TestMeasureFollowsTheory(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	lengths := []int{1024, 2048, 2560, 3072, 3584, 4096, 5000}
	obs := Profile{MinCut: SystemMinCut, MaxCut: SystemMaxCut, Devices: 4000}.Measure(rng, lengths)
	if len(obs) != len(lengths) {
		t.Fatalf("观测点数不对：%d", len(obs))
	}
	for _, o := range obs {
		if o.Empirical < 0 || o.Empirical > 1 {
			t.Fatalf("概率越界：%+v", o)
		}
		diff := o.Empirical - o.Theory
		if diff < -0.04 || diff > 0.04 {
			t.Fatalf("n=%d 实测 %v 偏离理论 %v 超过采样误差", o.Length, o.Empirical, o.Theory)
		}
	}
	if obs[0].Empirical != 0 || obs[len(obs)-1].Empirical != 1 {
		t.Fatal("带外两端应为 0 和 1")
	}
}

func TestPlanIntervals(t *testing.T) {
	cases := []struct {
		n    int
		want Decision
	}{
		{1, DecisionInline},
		{ReliableLen, DecisionInline},
		{ReliableLen + 1, DecisionExternalize},
		{ShortlinkMaxPayload, DecisionExternalize},
		{ShortlinkMaxPayload + 1, DecisionReject},
	}
	for _, c := range cases {
		if got := Plan(c.n); got != c.want {
			t.Fatalf("len=%d 决策=%s，want %s", c.n, got, c.want)
		}
	}
}

func TestMissingParams(t *testing.T) {
	u, _ := url.Parse("app://h?a=1&b=2&c=3")
	got := MissingParams(u.Query(), map[string]string{"a": "1"})
	if len(got) != 2 {
		t.Fatalf("应缺 b、c 两个键，got=%v", got)
	}
}

func repeat(s string, n int) string {
	out := make([]byte, 0, len(s)*n)
	for i := 0; i < n; i++ {
		out = append(out, s...)
	}
	return string(out)
}
