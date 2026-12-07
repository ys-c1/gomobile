// Command readsyncexp 运行已读跨设备同步对照实验：把“不同步（现状）”与
// “同步（服务端已读 + 按设备拉取 + 离线补传 + LWW + 手动重试）”两版
// 摊在同一批标定轨迹上，核对重复阅读占比、重复点击差值与拉取耗时。
//
// 用法：
//
//	go run ./cmd/readsyncexp            # 结果写到 artifacts/data/readsync.json
//	go run ./cmd/readsyncexp -out DIR   # 指定输出目录
//
// 退出码非 0 表示有核对项未通过（可接 CI / make exp）。
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"gomobile/internal/readsync"
)

func main() {
	out := flag.String("out", filepath.Join("artifacts", "data"), "报告输出目录")
	flag.Parse()

	r := readsync.RunExperiment()

	path := filepath.Join(*out, "readsync.json")
	if err := readsync.WriteReport(path, r); err != nil {
		fmt.Fprintln(os.Stderr, "write report failed:", err)
		os.Exit(1)
	}

	fmt.Println("== 标定轨迹 ==")
	c := r.Calibration
	fmt.Printf("通知 %d（重复组 %d / 单读 %d / 未读 %d），阅读动作 %d；题给重复阅读占比 %.0f%%，标定 %.2f%%\n",
		c.TotalNotifications, c.RepeatNotifications, c.SingleNotifications, c.UnreadNotifications,
		c.TotalClicks, c.GivenRepeatRate*100, c.ExpectedRepeatRate*100)

	fmt.Println("\n== 两版摊开（同一批事件） ==")
	printRow("不同步", r.NoSync)
	printRow("同步  ", r.Sync)

	fmt.Println("\n== 差值核对 ==")
	q := r.Recon
	fmt.Printf("跨设备重复阅读：%d → %d，Δ=%d\n", q.RepeatReadsNoSync, q.RepeatReadsSync, q.DeltaRepeatReads)
	fmt.Printf("同步版被幂等吸收的重复点击：%d 次（本机路径 %.0f ns/次）\n", q.DuplicateClicksSync, q.DupClickNsPerOp)
	fmt.Printf("拉取：%d 次 pull + %d 次 post；延迟探针 pull p50=%.2fms p95=%.2fms max=%.2fms（%d 样本，注入 8~11ms）\n",
		q.PullCallsSync, q.PostCallsSync, r.Latency.PullP50MS, r.Latency.PullP95MS, r.Latency.PullMaxMS, r.Latency.PullSamples)
	fmt.Printf("重复点击 vs 拉取耗时：比值约 %.0f×，单次绝对差 %.2f ms\n", q.LatencyGapRatio, q.LatencyGapMS)
	fmt.Printf("成本对账：重复处理浪费 %.0f ms − 建模传输 %.1f ms − 重复点击 %.3f ms = 净省 %.0f ms\n",
		q.WastedRepeatMS, q.ModeledTransportMS, q.DupClickCostMS, q.NetSavingMS)

	fmt.Println("\n== 保障场景 ==")
	for _, sc := range r.Scenarios {
		mark := "PASS"
		if !sc.OK {
			mark = "FAIL"
		}
		fmt.Printf("[%s] %s — %s\n", mark, sc.Name, sc.Detail)
	}

	failed := 0
	for _, chk := range r.Checks {
		if !chk.OK {
			failed++
			fmt.Printf("  ✗ %s：%s\n", chk.Name, chk.Detail)
		}
	}
	if failed > 0 {
		fmt.Printf("\n%d 项核对未通过；报告已写入 %s\n", failed, path)
		os.Exit(1)
	}
	fmt.Printf("\n全部 %d 项核对通过；报告已写入 %s\n", len(r.Checks), path)
}

func printRow(name string, m readsync.RunMetrics) {
	fmt.Printf("%s 点击=%-4d 状态前进=%-4d 重复阅读=%-3d 重复点击吸收=%-3d 重复率=%.1f%% 服务端回执=%-3d pull=%-4d post=%-4d 错误=%d\n",
		name, m.RawClicks, m.StateChangedClicks, m.RepeatReads, m.DuplicateClicks,
		m.RepeatReadRate*100, m.ServerReceipts, m.PullCalls, m.PostCalls, m.SyncErrors)
}
