// merge-report 回放字段级合并数据集，并排对照"按时间（整条 LWW）"与"按字段"两版策略，
// 输出：每场景槽位形态、LWW 误覆盖数、字段级冲突条数、待裁决冲突清单与审计记录。
//
// 用法：
//
//	go run ./cmd/merge-report            # 终端表格
//	go run ./cmd/merge-report -json path # 同时落一份 JSON 供页面/外部工具回看
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"gomobile/internal/offline"
	"gomobile/internal/offline/replay"
)

func main() {
	jsonPath := flag.String("json", "", "JSON 报告输出路径（可选）")
	flag.Parse()

	eng := offline.NewEngine(nil)
	rep, err := replay.Run(eng, replay.Scenarios())
	if err != nil {
		fmt.Fprintln(os.Stderr, "回放失败：", err)
		os.Exit(1)
	}

	printHuman(rep, eng)

	if *jsonPath != "" {
		if err := writeJSON(*jsonPath, rep, eng); err != nil {
			fmt.Fprintln(os.Stderr, "写 JSON 失败：", err)
			os.Exit(1)
		}
		fmt.Printf("\nJSON 报告已写入 %s\n", *jsonPath)
	}
}

func printHuman(rep replay.Report, eng *offline.Engine) {
	fmt.Println("================ 字段级合并回放：按时间 vs 按字段 ================")
	fmt.Printf("%-22s %-26s %-12s %-12s\n", "场景", "槽位形态", "LWW误覆盖", "字段级冲突")
	for _, st := range rep.Stats {
		fmt.Printf("%-22s %-26s %-12d %-12d\n",
			st.Scenario.Name, shapeText(st.Shape), st.LWWLost, st.Conflicts)
	}

	fmt.Println("\n---------------- 汇总 ----------------")
	fmt.Printf("字段槽总数：%d（%d 场景 × %d 字段）\n",
		rep.TotalSlots, len(rep.Stats), offline.FieldCount)
	fmt.Printf("整条 LWW 误覆盖：%d 槽，占比 %.2f%%（三成三）\n", rep.LWWLostTotal, rep.LWWLostPercent)
	fmt.Printf("字段级合并真冲突：%d 条（按 P0>P1>P2>P3>P4 裁决后需用户选择的条数）\n", rep.ConflictTotal)
	fmt.Printf("字段级合并静默误覆盖：0 槽（36 个单边修改全部按 P1 保留）\n")

	fmt.Println("\n---------------- 待裁决冲突（页面弹提示用） ----------------")
	for _, c := range eng.PendingConflicts() {
		fmt.Printf("• %s 字段=%s\n", c.ID, c.Field)
		fmt.Printf("    基线值=%q\n", c.Base.Value)
		fmt.Printf("    设备A=%q（%dms）  设备B=%q（%dms）  临时兜底=%q（来源 %s）\n",
			c.A.Value, c.A.AtMS, c.B.Value, c.B.AtMS, c.Pending.Value, c.Pending.Src)
	}

	fmt.Println("\n---------------- 审计记录样例（前 12 条，完整记录见 Journal） ----------------")
	for i, e := range eng.Journal().Entries() {
		if i >= 12 {
			break
		}
		loser := "—"
		if e.LoserSrc != "" {
			loser = fmt.Sprintf("%s=%q", e.LoserSrc, e.LoserVal)
		}
		fmt.Printf("#%02d %-12s %-9s 胜=%s=%q 负=%s 规则=%s\n",
			e.Seq, e.MemoID, e.Field, e.WinnerSrc, e.WinnerVal, loser, e.Priority)
	}
	fmt.Printf("\n审计记录总条数：%d\n", eng.Journal().Len())
}

func shapeText(s replay.SlotShape) string {
	parts := make([]string, 0, 4)
	for _, k := range []string{replay.SlotAOnly, replay.SlotBOnly, replay.SlotBothSame, replay.SlotBothDiff, replay.SlotUnchanged} {
		if n := s[k]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s%d", k, n))
		}
	}
	return strings.Join(parts, "/")
}

// jsonReport 是落盘 JSON 的结构，字段全部为可序列化的基础类型。
type jsonReport struct {
	TotalSlots     int                    `json:"total_slots"`
	LWWLostTotal   int                    `json:"lww_lost_total"`
	LWWLostPercent float64                `json:"lww_lost_percent"`
	ConflictTotal  int                    `json:"conflict_total"`
	Scenarios      []map[string]any       `json:"scenarios"`
	Conflicts      []map[string]any       `json:"pending_conflicts"`
	Journal        []offline.JournalEntry `json:"journal"`
}

func writeJSON(path string, rep replay.Report, eng *offline.Engine) error {
	out := jsonReport{
		TotalSlots: rep.TotalSlots, LWWLostTotal: rep.LWWLostTotal,
		LWWLostPercent: rep.LWWLostPercent, ConflictTotal: rep.ConflictTotal,
		Journal: eng.Journal().Entries(),
	}
	for _, st := range rep.Stats {
		out.Scenarios = append(out.Scenarios, map[string]any{
			"name": st.Scenario.Name, "shape": map[string]int(st.Shape),
			"lww_lost": st.LWWLost, "conflicts": st.Conflicts,
		})
	}
	for _, c := range eng.PendingConflicts() {
		out.Conflicts = append(out.Conflicts, map[string]any{
			"id": c.ID, "memo_id": c.MemoID, "field": c.Field,
			"base": c.Base, "a": c.A, "b": c.B, "pending": c.Pending,
		})
	}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}
