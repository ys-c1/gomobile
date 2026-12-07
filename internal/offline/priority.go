// Package offline 的优先级规则。
//
// 字段级合并不是"谁晚听谁的"，而是按下列优先级逐字段裁决。
// 数字越小优先级越高，任何高优先级命中后低优先级不再参与。
package offline

// Priority 是单字段裁决的优先级档。
type Priority int

const (
	// P0UserChoice 用户在冲突提示页手动选择，最高优先级，可覆盖一切自动结论。
	P0UserChoice Priority = 0
	// P1SingleSide 只有一台设备改过该字段（相对共同基线），直接采用该设备的值。
	// 这是字段级合并消灭"误覆盖"的关键：另一台没动过的字段没有发言权。
	P1SingleSide Priority = 1
	// P2SameChange 两台设备都改过，但改成了相同的值，等价无冲突，任取一份并双设备署名。
	P2SameChange Priority = 2
	// P3LatestWins 两台都改成不同值（真冲突）且用户尚未裁决前的临时兜底：
	// 取字段级时间较晚的一份，同时登记为待裁决冲突，绝不静默落盘为最终结论。
	P3LatestWins Priority = 3
	// P4Base 双方都没改过，沿用共同基线。
	P4Base Priority = 4
)

// String 便于审计与日志。
func (p Priority) String() string {
	switch p {
	case P0UserChoice:
		return "P0-用户裁决"
	case P1SingleSide:
		return "P1-单边修改"
	case P2SameChange:
		return "P2-同向修改"
	case P3LatestWins:
		return "P3-时间兜底(待裁决)"
	case P4Base:
		return "P4-基线"
	}
	return "未知"
}

// ReasonCode 是审计记录里的机器可读原因码。
const (
	ReasonUserChoice = "user_choice"
	ReasonSingleSide = "single_side"
	ReasonSameChange = "same_change"
	ReasonLatestWins = "latest_wins_pending"
	ReasonBase       = "base"
	ReasonAuto       = "auto" // 整条 LWW 对照实现专用
)

// reasonOf 把优先级档映射成原因码。
func reasonOf(p Priority) string {
	switch p {
	case P0UserChoice:
		return ReasonUserChoice
	case P1SingleSide:
		return ReasonSingleSide
	case P2SameChange:
		return ReasonSameChange
	case P3LatestWins:
		return ReasonLatestWins
	case P4Base:
		return ReasonBase
	}
	return "unknown"
}

// OrderedPriorities 按高到低列出全部档位，供文档与测试枚举。
var OrderedPriorities = []Priority{P0UserChoice, P1SingleSide, P2SameChange, P3LatestWins, P4Base}
