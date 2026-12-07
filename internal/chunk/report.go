package chunk

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// Analysis 是一次完整核对的全部产物。
type Analysis struct {
	GeneratedAt time.Time         `json:"generated_at"`
	GoVersion   string            `json:"go_version"`
	GOOS        string            `json:"goos"`
	GOARCH      string            `json:"goarch"`
	NumCPU      int               `json:"num_cpu"`
	Sweep       *SweepResult      `json:"sweep"`
	Loss        *RecoveryScenario `json:"loss_recovery"`
	Corrupt     *RecoveryScenario `json:"corrupt_recovery"`
	Negotiation []NegotiationCase `json:"negotiation_cases"`
	ArrayE2E    *ArrayE2EResult   `json:"array_e2e_20k"`
	Paths       map[string]string `json:"paths"`
}

// RunAnalysis 跑两版对照、尺寸扫描、协商矩阵与故障重传场景，
// 把 JSON 报告、Markdown 报告与重传 trace 写入 outDir（通常 artifacts/chunk）。
func RunAnalysis(outDir string) (*Analysis, error) {
	if outDir == "" {
		outDir = "artifacts/chunk"
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建输出目录 %s: %w", outDir, err)
	}

	a := &Analysis{
		GeneratedAt: time.Now(),
		GoVersion:   runtime.Version(), GOOS: runtime.GOOS, GOARCH: runtime.GOARCH,
		NumCPU:      runtime.NumCPU(),
		Sweep:       RunSweep(),
		Loss:        RunRecoveryScenario(),
		Corrupt:     RunCorruptScenario(),
		Negotiation: RunNegotiationCases(),
		ArrayE2E:    RunArrayE2E(DefaultWantBytes, nil),
		Paths:       map[string]string{},
	}

	jsonPath := filepath.Join(outDir, "chunk-report.json")
	if err := writeJSON(jsonPath, a); err != nil {
		return nil, err
	}
	a.Paths["report_json"] = jsonPath

	tracePath := filepath.Join(outDir, "retransmit-trace.jsonl")
	if err := writeRetransmitTrace(tracePath, a.Loss); err != nil {
		return nil, err
	}
	a.Paths["retransmit_trace"] = tracePath

	mdPath := filepath.Join(outDir, "chunk-report.md")
	if err := os.WriteFile(mdPath, []byte(RenderMarkdown(a)), 0o644); err != nil {
		return nil, fmt.Errorf("写 Markdown 报告: %w", err)
	}
	a.Paths["report_md"] = mdPath

	// 路径补写进 JSON（Paths 在首次序列化后才填满，再写一次）。
	if err := writeJSON(jsonPath, a); err != nil {
		return nil, err
	}
	return a, nil
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化报告: %w", err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		return fmt.Errorf("写 %s: %w", path, err)
	}
	return nil
}

// writeRetransmitTrace 把丢片场景每一轮的缺失/重发写成 JSONL，
// 每行一个事件，便于回放核对“只重发缺的那几片”。
func writeRetransmitTrace(path string, sc *RecoveryScenario) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	if err := enc.Encode(map[string]any{
		"event": "transfer-start", "tid": sc.Stats.TID,
		"total_chunks": sc.TotalChunks, "faulty_seqs": sc.FaultySeqs,
	}); err != nil {
		return err
	}
	// 初发：全部序号。
	all := make([]int, sc.TotalChunks)
	for i := range all {
		all[i] = i
	}
	if err := enc.Encode(map[string]any{"event": "initial-send", "seqs": all}); err != nil {
		return err
	}
	for _, r := range sc.Stats.Rounds {
		if err := enc.Encode(map[string]any{
			"event": "nak", "round": r.Round, "missing": r.Missing,
		}); err != nil {
			return err
		}
		if err := enc.Encode(map[string]any{
			"event": "selective-retransmit", "round": r.Round, "seqs": r.Retransmit,
		}); err != nil {
			return err
		}
	}
	if err := enc.Encode(map[string]any{
		"event": "complete", "assembled_match": sc.AssembledMatch,
		"frame_crossings": sc.Stats.FrameCrossings,
		"retrans_frames":  sc.Stats.RetransFrames,
	}); err != nil {
		return err
	}
	return nil
}

// ConsoleSummary 是命令行打印的精简结论。
func ConsoleSummary(a *Analysis) string {
	s := a.Sweep
	b := s.Band
	return fmt.Sprintf(`分片核对完成：
  语料：%d 条 / %.1f KiB；观测窗口 %d 帧（锚定 3000ms@60Hz 与 31%%）
  不分片基线：单片阻塞 %.1f ms（页面模型），卡顿 %d 帧 = %.1f%%
  推荐区间：%d–%d B/片（约 %d–%d 条/片），默认 %d B（约 %d 条）
  区间两端桥调用：下沿 %d 次 / 上沿 %d 次（零丢包，含协商+核对 2 次控制往返）
  老原生固定档：%d B 原始片（整帧 ≤ %d B），片数约 %d
  丢片重传：缺 %v → 只重发 %d 片（总穿越 %d），拼包一致=%v
  两万条数组 E2E：%d 批，收到 %d 条，DeepEqual=%v
  报告：%s
`,
		s.CorpusCount, float64(s.CorpusBytes)/1024, s.TraceFrames,
		s.Baseline.PageSliceMaxMS, s.Baseline.JankFrames, s.Baseline.JankShare*100,
		b.LoBytes, b.HiBytes, b.LoRecords, b.HiRecords, b.DefaultBytes, b.DefaultRecords,
		b.LoBridgeCalls, b.HiBridgeCalls,
		s.LegacyChunk, LegacyFrameBytes, (s.CorpusBytes+s.LegacyChunk-1)/s.LegacyChunk,
		a.Loss.FaultySeqs, a.Loss.Stats.RetransFrames, a.Loss.Stats.FrameCrossings, a.Loss.AssembledMatch,
		a.ArrayE2E.Batches, a.ArrayE2E.RecordsGot, a.ArrayE2E.DeepEqual,
		a.Paths["report_md"])
}
