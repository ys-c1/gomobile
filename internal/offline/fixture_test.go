package offline

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

// TestBenchmarkSpecVolumeRatio 核对 200MiB 场景的规格账本：
// 整包体积、v1→v2 变更字节、约 6 倍传输差，以及 v1→v3 并集。
func TestBenchmarkSpecVolumeRatio(t *testing.T) {
	spec := BenchmarkSpec()
	total := spec.TotalBytes()
	const miB = int64(1 << 20)
	if total < 199*miB || total > 202*miB {
		t.Fatalf("基准包总体积应在 199–202 MiB，实为 %.2f MiB", float64(total)/float64(miB))
	}

	v2 := BenchmarkV2Changes()
	v3 := BenchmarkV3Changes()
	for p := range v2 {
		if _, ok := spec.File(p); !ok {
			t.Fatalf("v2 变更路径不在规格中: %s", p)
		}
	}
	for p := range v3 {
		if _, ok := spec.File(p); !ok {
			t.Fatalf("v3 变更路径不在规格中: %s", p)
		}
		if _, overlap := v2[p]; overlap {
			t.Fatalf("v2/v3 变更路径应互不重叠（本场景设计）: %s", p)
		}
	}

	churn2 := spec.ChurnBytes(v2)
	churn3Extra := spec.ChurnBytes(v3)
	if churn2 != 34112<<10 {
		t.Fatalf("v2 变更字节应为 34112 KiB，实为 %d", churn2/1024)
	}
	if churn3Extra != 6304<<10 {
		t.Fatalf("v3 新增变更应为 6304 KiB，实为 %d", churn3Extra/1024)
	}
	ratio := float64(total) / float64(churn2)
	if ratio < 5.9 || ratio > 6.15 {
		t.Fatalf("整包/增量体积比应约 6.0，实为 %.3f", ratio)
	}
	unionV1V3 := churn2 + churn3Extra
	if unionV1V3 != 40416<<10 {
		t.Fatalf("v1→v3 并集应为 40416 KiB，实为 %d", unionV1V3/1024)
	}
	t.Logf("整包=%.2f MiB；v1→v2 增量=%.2f MiB；比值=%.2f×；v1→v3 并集=%.2f MiB",
		float64(total)/float64(miB), float64(churn2)/float64(miB), ratio, float64(unionV1V3)/float64(miB))
}

func TestBuildTreeDeterministicAndHardlinkClone(t *testing.T) {
	spec := TreeSpec{PackageID: "tiny", Files: []FileSpec{
		specFile("shell/index.html", 128),
		specFile("pages/home/a.jpg", 1024),
		specFile("assets/js/app.js", 256),
	}}
	dirA := filepath.Join(t.TempDir(), "a")
	dirB := filepath.Join(t.TempDir(), "b")
	if err := BuildTree(dirA, spec, nil); err != nil {
		t.Fatal(err)
	}
	if err := BuildTree(dirB, spec, nil); err != nil {
		t.Fatal(err)
	}
	for _, f := range spec.Files {
		ha := sha256File(t, filepath.Join(dirA, f.Path))
		hb := sha256File(t, filepath.Join(dirB, f.Path))
		if ha != hb {
			t.Fatalf("相同规格生成内容不确定: %s", f.Path)
		}
	}

	// 硬链接克隆：未变更文件共享 inode；RewriteFiles 先 Remove 再写，不污染源树。
	clone := filepath.Join(t.TempDir(), "clone")
	if err := CloneTreeHardlinks(dirA, clone); err != nil {
		t.Fatal(err)
	}
	srcInfo, _ := os.Stat(filepath.Join(dirA, "assets/js/app.js"))
	clnInfo, _ := os.Stat(filepath.Join(clone, "assets/js/app.js"))
	if !os.SameFile(srcInfo, clnInfo) {
		t.Fatal("硬链接克隆后未变更文件应共享 inode")
	}
	gens := map[string]int{"assets/js/app.js": 9}
	if err := RewriteFiles(clone, spec, gens); err != nil {
		t.Fatal(err)
	}
	if os.SameFile(srcInfo, mustStat(t, filepath.Join(clone, "assets/js/app.js"))) {
		t.Fatal("重写变更文件后应断开与源树的 inode 共享")
	}
	if sha256File(t, filepath.Join(dirA, "assets/js/app.js")) !=
		sha256File(t, filepath.Join(dirB, "assets/js/app.js")) {
		t.Fatal("重写克隆树不得改变源版本树内容")
	}
}

func sha256File(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func mustStat(t *testing.T, p string) os.FileInfo {
	t.Helper()
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return st
}
