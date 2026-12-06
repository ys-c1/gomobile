// Command sceneexp 运行现场还原实验：把“不还原”与“还原”两版摊开，
// 统计白屏占比，并对每个持久化字段做“少存一个字段”的对照实验。
//
// 用法：
//
//	go run ./cmd/sceneexp            # 结果写到 artifacts/data/scene.json
//	go run ./cmd/sceneexp -out DIR   # 指定输出目录
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"gomobile/internal/scene"
)

type fieldRow struct {
	Field        string  `json:"field"`
	Label        string  `json:"label"`
	White        int     `json:"white"`
	Sessions     int     `json:"sessions"`
	WhiteRate    float64 `json:"whiteRate"`
	Jumps        int     `json:"jumps"`
	FormsLost    int     `json:"formsLost"`
	BackMismatch int     `json:"backMismatch"`
	MergedPairs  int     `json:"mergedPairs"`
	BuildCalls   int     `json:"buildCalls"`
	Duplicate    int     `json:"duplicateBuilds"`
	Intact       int     `json:"intact"`
	IntactRate   float64 `json:"intactRate"`
}

type payload struct {
	Sessions    int        `json:"sessions"`
	Baseline    row        `json:"baseline"`
	SkipTopOnly row        `json:"skipTopOnly"`
	StackOnly   row        `json:"stackOnly"`
	Full        row        `json:"full"`
	Ablations   []fieldRow `json:"ablations"`
}

type row struct {
	White        int     `json:"white"`
	WhiteRate    float64 `json:"whiteRate"`
	Sessions     int     `json:"sessions"`
	Jumps        int     `json:"jumps"`
	FormsLost    int     `json:"formsLost"`
	BackMismatch int     `json:"backMismatch"`
	BuildCalls   int     `json:"buildCalls"`
	Duplicate    int     `json:"duplicateBuilds"`
	Intact       int     `json:"intact"`
	IntactRate   float64 `json:"intactRate"`
}

func rowOf(s scene.Stats) row {
	return row{
		White: s.White, WhiteRate: s.WhiteRate(), Sessions: s.Sessions,
		Jumps: s.Jumps, FormsLost: s.FormsLost, BackMismatch: s.BackMismatch,
		BuildCalls: s.BuildCalls, Duplicate: s.DuplicateBuilds,
		Intact: s.Intact, IntactRate: s.IntactRate(),
	}
}

func fieldRowOf(s scene.Stats, f scene.Field) fieldRow {
	return fieldRow{
		Field: string(f), Label: f.Label(),
		White: s.White, Sessions: s.Sessions, WhiteRate: s.WhiteRate(),
		Jumps: s.Jumps, FormsLost: s.FormsLost, BackMismatch: s.BackMismatch,
		MergedPairs: s.MergedPairs, BuildCalls: s.BuildCalls,
		Duplicate: s.DuplicateBuilds, Intact: s.Intact, IntactRate: s.IntactRate(),
	}
}

func main() {
	out := flag.String("out", filepath.Join("artifacts", "data"), "输出目录")
	flag.Parse()

	reg, err := scene.NewWorkloadRegistry()
	if err != nil {
		fmt.Fprintln(os.Stderr, "init failed:", err)
		os.Exit(1)
	}
	wl := scene.Workload()

	p := payload{Sessions: len(wl)}
	p.Baseline = rowOf(scene.RunNoRestore(reg, wl))
	p.SkipTopOnly = rowOf(scene.RunSkipLayers(reg, wl))
	p.StackOnly = rowOf(scene.RunNoScroll(reg, wl))
	p.Full = rowOf(scene.RunFull(reg, wl))
	for _, f := range scene.Fields() {
		p.Ablations = append(p.Ablations, fieldRowOf(scene.RunAblation(reg, wl, f), f))
	}

	if err := os.MkdirAll(*out, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "mkdir failed:", err)
		os.Exit(1)
	}
	path := filepath.Join(*out, "scene.json")
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, "marshal failed:", err)
		os.Exit(1)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write failed:", err)
		os.Exit(1)
	}

	printRows := func(name string, r row) {
		fmt.Printf("%-12s 白屏 %d/%d (%.1f%%)  跳顶 %d  丢表单 %d  返回链错 %d  重建 %d  完整 %d\n",
			name, r.White, r.Sessions, r.WhiteRate*100, r.Jumps, r.FormsLost, r.BackMismatch, r.BuildCalls, r.Intact)
	}
	printRows("不还原", p.Baseline)
	printRows("只建栈顶", p.SkipTopOnly)
	printRows("只还原栈", p.StackOnly)
	printRows("完整还原", p.Full)
	for _, a := range p.Ablations {
		fmt.Printf("%-12s 白屏 %d/%d (%.1f%%)  跳顶 %d  丢表单 %d  返回链错 %d  合并 %d  重复重建 %d\n",
			"缺"+a.Label, a.White, a.Sessions, a.WhiteRate*100, a.Jumps, a.FormsLost, a.BackMismatch, a.MergedPairs, a.Duplicate)
	}
	fmt.Println("已写入", path)
}
