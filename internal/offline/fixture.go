package offline

import (
	"fmt"
	"hash/fnv"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
)

// FileSpec 描述资源树中的一个文件（路径、字节数、内容种子）。
type FileSpec struct {
	Path string
	Size int64
	// Seed 由路径派生，保证同一规格在任意机器上生成相同内容。
	Seed int64
}

// TreeSpec 是一棵离线包资源树的声明。
type TreeSpec struct {
	PackageID string
	Files     []FileSpec
}

// TotalBytes 返回声明的总字节数。
func (s TreeSpec) TotalBytes() int64 {
	var n int64
	for _, f := range s.Files {
		n += f.Size
	}
	return n
}

// File 按路径查规格。
func (s TreeSpec) File(path string) (FileSpec, bool) {
	for _, f := range s.Files {
		if f.Path == path {
			return f, true
		}
	}
	return FileSpec{}, false
}

// Paths 返回排序后的全部路径。
func (s TreeSpec) Paths() []string {
	out := make([]string, 0, len(s.Files))
	for _, f := range s.Files {
		out = append(out, f.Path)
	}
	sort.Strings(out)
	return out
}

func kiB(n int64) int64 { return n << 10 }

func specFile(path string, size int64) FileSpec {
	h := fnv.New64a()
	_, _ = h.Write([]byte(path))
	return FileSpec{Path: path, Size: size, Seed: int64(h.Sum64())}
}

// seqFiles 生成 prefix + 序号（width 位零填充，width<=0 不填充）+ ext 的文件规格。
func seqFiles(prefix string, start, count, width int, size int64, ext string) []FileSpec {
	out := make([]FileSpec, 0, count)
	for i := start; i < start+count; i++ {
		name := fmt.Sprintf("%s%0*d%s", prefix, width, i, ext)
		if width <= 0 {
			name = fmt.Sprintf("%s%d%s", prefix, i, ext)
		}
		out = append(out, specFile(name, size))
	}
	return out
}

// BenchmarkSpec 返回建模的约 200 MiB 离线页面资源包布局（实测 205,036 KiB ≈ 200.2 MiB）。
//
// 目录与体量按真实 H5 离线包分布设定：商品/共享图片与字体占大头，
// JS/CSS/数据/壳占小头。v1→v2 变更集 BenchmarkV2Changes 调参后
// 变更字节为 34,112 KiB，整包/增量 ≈ 6.01 倍。
func BenchmarkSpec() TreeSpec {
	var f []FileSpec
	add := func(path string, size int64) { f = append(f, specFile(path, size)) }

	// shell/ 离线壳与入口（308 KiB）。
	add("shell/index.html", kiB(32))
	add("shell/bootstrap.js", kiB(256))
	add("shell/offline.html", kiB(16))
	add("shell/app.webmanifest", kiB(4))

	// pages/home 首页（2,904 KiB）。
	add("pages/home/index.html", kiB(64))
	add("pages/home/hero.jpg", kiB(512))
	f = append(f, seqFiles("pages/home/img-", 0, 6, 2, kiB(384), ".jpg")...) // img-00..05
	add("pages/home/data.json", kiB(24))

	// pages/shop 商城页（61,792 KiB = 60.3 MiB）：120 张商品图。
	add("pages/shop/index.html", kiB(96))
	add("pages/shop/list.json", kiB(256))
	f = append(f, seqFiles("pages/shop/p-", 0, 120, 3, kiB(512), ".jpg")...) // p-000..119

	// pages/mine 我的（4,432 KiB）。
	add("pages/mine/index.html", kiB(48))
	add("pages/mine/avatar.jpg", kiB(256))
	f = append(f, seqFiles("pages/mine/m-", 0, 8, 2, kiB(512), ".jpg")...) // m-00..07
	add("pages/mine/profile.json", kiB(32))

	// pages/order 订单（2,480 KiB，跨版本稳定）。
	add("pages/order/index.html", kiB(48))
	f = append(f, seqFiles("pages/order/o-", 0, 6, 2, kiB(384), ".jpg")...) // o-00..05
	add("pages/order/orders.json", kiB(128))

	// assets/js 脚本分片（12,288 KiB，20 个 chunk）。
	add("assets/js/runtime.js", kiB(256))
	add("assets/js/vendor-react.js", kiB(1024))
	add("assets/js/vendor-utils.js", kiB(768))
	add("assets/js/vendor-ui.js", kiB(1536))
	add("assets/js/chunk-home.js", kiB(512))
	add("assets/js/chunk-shop.js", kiB(1024))
	add("assets/js/chunk-mine.js", kiB(768))
	add("assets/js/chunk-order.js", kiB(512))
	f = append(f, seqFiles("assets/js/chunk-common-", 1, 3, 0, kiB(768), ".js")...)  // 1..3
	f = append(f, seqFiles("assets/js/chunk-common-", 4, 3, 0, kiB(512), ".js")...)  // 4..6
	f = append(f, seqFiles("assets/js/chunk-common-", 7, 4, 0, kiB(384), ".js")...)  // 7..10
	f = append(f, seqFiles("assets/js/chunk-common-", 11, 2, 0, kiB(256), ".js")...) // 11..12

	// assets/css 样式（4,096 KiB，13 个文件）。
	add("assets/css/base.css", kiB(256))
	add("assets/css/reset.css", kiB(256))
	add("assets/css/theme.css", kiB(512))
	add("assets/css/pages-home.css", kiB(128))
	add("assets/css/pages-shop.css", kiB(384))
	add("assets/css/pages-mine.css", kiB(128))
	add("assets/css/pages-order.css", kiB(128))
	f = append(f, seqFiles("assets/css/components-", 1, 6, 0, kiB(384), ".css")...) // 1..6

	// assets/img 共享图片（77,824 KiB = 76 MiB，152 张）。
	f = append(f, seqFiles("assets/img/shared-", 0, 152, 3, kiB(512), ".jpg")...) // shared-000..151

	// assets/fonts 字体（28,672 KiB = 28 MiB，14 个）。
	f = append(f, seqFiles("assets/fonts/font-", 0, 14, 2, miB(2), ".woff2")...)

	// data 离线数据（10,240 KiB，20 个 JSON）。
	f = append(f, seqFiles("data/catalog-", 0, 20, 2, kiB(512), ".json")...) // catalog-00..19

	return TreeSpec{PackageID: "bench-pages", Files: f}
}

func miB(n int64) int64 { return n << 20 }

// BenchmarkV2Changes 返回 v1→v2 的变更路径及其内容代次（=2）。
// 变更合计 34,112 KiB：shell 32 + home 576 + shop 26,464 + js 3,584
// + css 896 + img 1,024 + data 1,536。
func BenchmarkV2Changes() map[string]int {
	m := map[string]int{
		"shell/index.html":          2,
		"pages/home/index.html":     2,
		"pages/home/hero.jpg":       2,
		"pages/shop/index.html":     2,
		"pages/shop/list.json":      2,
		"assets/js/vendor-react.js": 2,
		"assets/js/vendor-ui.js":    2,
		"assets/js/chunk-shop.js":   2,
		"assets/css/theme.css":      2,
		"assets/css/pages-shop.css": 2,
		"assets/img/shared-000.jpg": 2,
		"assets/img/shared-001.jpg": 2,
		"data/catalog-00.json":      2,
		"data/catalog-01.json":      2,
		"data/catalog-02.json":      2,
	}
	for i := 0; i < 51; i++ { // p-000..p-050 商城图重拍
		m[fmt.Sprintf("pages/shop/p-%03d.jpg", i)] = 2
	}
	return m
}

// BenchmarkV3Changes 返回 v2→v3 的新增变更路径及其内容代次（=3）。
// 与 v2 变更路径互不重叠，v1→v3 并集为 40,416 KiB。
func BenchmarkV3Changes() map[string]int {
	m := map[string]int{
		"pages/mine/profile.json": 3,
		"assets/js/chunk-mine.js": 3,
		"data/catalog-05.json":    3,
		"data/catalog-06.json":    3,
		"pages/home/img-00.jpg":   3,
	}
	for i := 0; i < 8; i++ {
		m[fmt.Sprintf("pages/mine/m-%02d.jpg", i)] = 3
	}
	return m
}

// ChurnBytes 返回变更集合中文件的声明字节合计。
func (s TreeSpec) ChurnBytes(changed map[string]int) int64 {
	var n int64
	for p := range changed {
		if f, ok := s.File(p); ok {
			n += f.Size
		}
	}
	return n
}

// writeDeterministic 用路径种子 + 代次生成确定性内容并写入 path。
// 同一 (path, generation) 永远得到同一字节流；不同代次内容必然不同。
func writeDeterministic(path string, size, seed int64, generation int64) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	genSeed := seed + int64(uint64(generation)*0x9E3779B97F4A7C15)
	src := rand.New(rand.NewSource(genSeed))
	if _, err := io.CopyN(f, src, size); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// BuildTree 按规格在 dir 下生成整棵树；gens 给出变更路径的内容代次，
// 未列出的文件使用代次 0（所有版本中保持不变的基准内容）。
func BuildTree(dir string, spec TreeSpec, gens map[string]int) error {
	for _, f := range spec.Files {
		var gen int64
		if g, ok := gens[f.Path]; ok {
			gen = int64(g)
		}
		if err := writeDeterministic(filepath.Join(dir, filepath.FromSlash(f.Path)), f.Size, f.Seed, gen); err != nil {
			return fmt.Errorf("生成 %s: %w", f.Path, err)
		}
	}
	return nil
}

// RewriteFiles 只重写 gens 中的文件。调用前若目标文件是硬链接，
// 先 Remove 以断开共享 inode，避免改写污染其他版本树。
func RewriteFiles(dir string, spec TreeSpec, gens map[string]int) error {
	for p, gen := range gens {
		f, ok := spec.File(p)
		if !ok {
			return fmt.Errorf("变更路径不在规格中: %s", p)
		}
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := writeDeterministic(full, f.Size, f.Seed, int64(gen)); err != nil {
			return fmt.Errorf("重写 %s: %w", p, err)
		}
	}
	return nil
}

// CloneTreeHardlinks 把 src 树以硬链接方式克隆到 dst（同一文件系统零数据拷贝），
// 用于快速构造「上一版本树」：未变更文件与源版本共享 inode。
func CloneTreeHardlinks(src, dst string) error {
	return filepath.WalkDir(src, func(full string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, relOrPanic(src, full)), 0o755)
		}
		if d.Type()&os.ModeType != 0 {
			return nil
		}
		rel, err := filepath.Rel(src, full)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.Link(full, target); err != nil {
			return copyFile(full, target)
		}
		return nil
	})
}

func relOrPanic(base, full string) string {
	rel, err := filepath.Rel(base, full)
	if err != nil {
		return "."
	}
	return rel
}
