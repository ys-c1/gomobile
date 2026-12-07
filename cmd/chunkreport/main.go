// Command chunkreport 跑大数组分片的两版对照、尺寸扫描、协商与重传核对，
// 把 JSON/Markdown 报告与重传 trace 写到 artifacts/chunk（默认）。
//
//	go run ./cmd/chunkreport [outDir]
//	make chunkreport
package main

import (
	"fmt"
	"os"

	"gomobile/internal/chunk"
)

func main() {
	outDir := "artifacts/chunk"
	if len(os.Args) > 1 {
		outDir = os.Args[1]
	}
	a, err := chunk.RunAnalysis(outDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "chunkreport failed:", err)
		os.Exit(1)
	}
	fmt.Print(chunk.ConsoleSummary(a))
	fmt.Println("\nMarkdown 报告已写入:", a.Paths["report_md"])
}
