// replay 的固定数据集。
//
// 18 个场景 × 6 字段 = 108 个字段槽，按分叉后修改形态配平：
//
//	纯单边场景 6 个：36 个单边槽（仅 A 改 18、仅 B 改 18），整条 LWW 下全部被吞；
//	纯同向场景 9 个：54 个双方同改槽，LWW 与字段级都不丢值；
//	双改冲突场景 3 个（S16-S18）：9 个真冲突 + 9 个同向槽。
//
// 整条 LWW 的误覆盖 = 36 槽，占比 36/108 = 33.33%（三成三）；
// 字段级合并把这 36 个单边槽全部保留，真冲突恰好 9 条，交用户在页面选择。
package replay

import (
	"strconv"

	"gomobile/internal/offline"
)

// 基线备忘的字段初值，每个场景都从同一份基线分叉。
const (
	baseTitle    = "周会纪要"
	baseContent  = "十点会议室讨论预算"
	baseTags     = "工作"
	baseColor    = "blue"
	basePinned   = "0"
	baseRemindAt = "2026-12-10T10:00:00Z"
)

func baseMemo() offline.Memo {
	return offline.Memo{
		ID: "memo", Title: baseTitle, Content: baseContent, Tags: baseTags,
		Color: baseColor, Pinned: basePinned, RemindAt: baseRemindAt,
	}
}

// 时间锚点（毫秒）：同字段冲突时 B 更晚，P3 临时兜底应取 B；场景级 LWW 胜负另行配平。
const (
	tA    = int64(1_000)
	tB    = int64(2_000)
	tEven = int64(1_500) // 双改场景两边整包时间相同，LWW 不制造单边丢失
)

// 各字段的替换值，按字段下标取，保证每个场景的值互不相同、且都偏离基线。
var altA = [offline.FieldCount]string{
	"标题-A", "正文-A", "标签-A", "color-a", "1", "2026-12-20T09:00:00Z",
}
var altB = [offline.FieldCount]string{
	"标题-B", "正文-B", "标签-B", "color-b", "2", "2026-12-20T18:00:00Z",
}
var altSame = [offline.FieldCount]string{
	"共同标题", "共同正文", "共同标签", "color-s", "1", "2026-12-25T08:00:00Z",
}

// setField 按字段下标改备忘的对应字段。
func setField(m offline.Memo, i int, v string) offline.Memo {
	switch offline.Fields[i] {
	case offline.FieldTitle:
		m.Title = v
	case offline.FieldContent:
		m.Content = v
	case offline.FieldTags:
		m.Tags = v
	case offline.FieldColor:
		m.Color = v
	case offline.FieldPinned:
		m.Pinned = v
	case offline.FieldRemindAt:
		m.RemindAt = v
	}
	return m
}

// Scenarios 返回 18 个确定性场景，修改形态覆盖全部优先级档位。
func Scenarios() []Scenario {
	var out []Scenario

	// S1-S3：只 A 改全部 6 字段，B 停在基线但整包时间更晚 → LWW 吞掉 A 的 6 槽。
	for k := 0; k < 3; k++ {
		a := baseMemo()
		for i := range offline.Fields {
			a = setField(a, i, altA[i])
		}
		out = append(out, Scenario{
			Name: scenarioName("S", k+1, "纯A单边-B更晚"),
			Base: baseMemo(), A: a, B: baseMemo(), AtA: tA, AtB: tB,
		})
	}

	// S4-S6：只 B 改全部 6 字段，A 停在基线但整包时间更晚 → LWW 吞掉 B 的 6 槽。
	for k := 0; k < 3; k++ {
		b := baseMemo()
		for i := range offline.Fields {
			b = setField(b, i, altB[i])
		}
		out = append(out, Scenario{
			Name: scenarioName("S", k+4, "纯B单边-A更晚"),
			Base: baseMemo(), A: baseMemo(), B: b, AtA: tB, AtB: tA,
		})
	}

	// S7-S15：两边把全部 6 字段改成相同值（P2 同向），任何策略都不丢值、不冲突。
	for k := 0; k < 9; k++ {
		a, b := baseMemo(), baseMemo()
		for i := range offline.Fields {
			a = setField(a, i, altSame[i])
			b = setField(b, i, altSame[i])
		}
		out = append(out, Scenario{
			Name: scenarioName("S", k+7, "双方同向六字段"),
			Base: baseMemo(), A: a, B: b, AtA: tEven, AtB: tEven,
		})
	}

	// S16-S17：4 个字段双方异改（真冲突，B 字段时间更晚），2 个字段同向。
	for k := 0; k < 2; k++ {
		a, b := baseMemo(), baseMemo()
		atA, atB := map[string]int64{}, map[string]int64{}
		for i, f := range offline.Fields {
			if i < 4 {
				a = setField(a, i, altA[i])
				b = setField(b, i, altB[i])
				atA[f], atB[f] = tA, tB
			} else {
				a = setField(a, i, altSame[i])
				b = setField(b, i, altSame[i])
			}
		}
		out = append(out, Scenario{
			Name: scenarioName("S", k+16, "四冲突两同向"),
			Base: baseMemo(), A: a, B: b, AtA: tEven, AtB: tEven,
			FieldAtA: atA, FieldAtB: atB,
		})
	}

	// S18：5 个字段同向，最后 1 个字段双方异改（唯一真冲突）。
	{
		base := baseMemo()
		base.RemindAt = "2026-12-20T07:00:00Z" // 第三个值，保证 A/B 都偏离基线
		a, b := base, base
		for i := 0; i < 5; i++ {
			a = setField(a, i, altSame[i])
			b = setField(b, i, altSame[i])
		}
		a.RemindAt = altA[5]
		b.RemindAt = altB[5]
		out = append(out, Scenario{
			Name: "S18-五同向加一冲突", Base: base, A: a, B: b,
			AtA: tEven, AtB: tEven,
			FieldAtA: map[string]int64{offline.FieldRemindAt: tA},
			FieldAtB: map[string]int64{offline.FieldRemindAt: tB},
		})
	}

	return out
}

// scenarioName 生成形如 S1-纯A单边-B更晚 的名字。
func scenarioName(prefix string, n int, suffix string) string {
	return prefix + strconv.Itoa(n) + "-" + suffix
}
