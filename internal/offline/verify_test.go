package offline

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// buildTwoVersionPackages 在两个目录构造 v1/v2 包与清单：
// v2 中 pages/shop/p.jpg 内容变化，其余不变。
func buildTwoVersionPackages(t *testing.T) (v1Dir, v2Dir string, m1, m2 *Manifest) {
	t.Helper()
	root := t.TempDir()
	v1Dir = filepath.Join(root, "pkg-v1")
	v2Dir = filepath.Join(root, "pkg-v2")
	v1Files := map[string][]byte{
		"shell/index.html":      []byte("shell-v1"),
		"pages/home/index.html": []byte("home-v1"),
		"pages/home/hero.jpg":   []byte("home-hero-v1"),
		"pages/shop/index.html": []byte("shop-page-v1"),
		"pages/shop/p.jpg":      []byte("shop-pic-v1"),
		"assets/js/app.js":      []byte("app-v1"),
	}
	v2Files := map[string][]byte{
		"shell/index.html":      []byte("shell-v1"), // 不变
		"pages/home/index.html": []byte("home-v1"),
		"pages/home/hero.jpg":   []byte("home-hero-v1"),
		"pages/shop/index.html": []byte("shop-page-v2"),        // 页面文档变
		"pages/shop/p.jpg":      []byte("shop-pic-v2-changed"), // 图片变
		"assets/js/app.js":      []byte("app-v1"),
	}
	writeFiles(t, v1Dir, v1Files)
	writeFiles(t, v2Dir, v2Files)
	_, priv := testKeyPair(t)
	m1, _ = signedManifestFromTree(t, v1Dir, "p", "1.0.0", 1, priv)
	m2, _ = signedManifestFromTree(t, v2Dir, "p", "1.1.0", 2, priv)
	return
}

func TestVerifyPackagePerDirectoryIsolation(t *testing.T) {
	_, v2Dir, _, m2 := buildTwoVersionPackages(t)

	rs := VerifyPackage(v2Dir, m2)
	if !AllDirsOK(rs) {
		t.Fatalf("健康包应全部目录通过: %+v", rs)
	}

	// 模拟 pages/shop 目录中一个文件损坏：删除硬链接视图后写入坏内容
	//（Remove 再 Write 以断开可能的硬链接，模拟包文件位腐/损坏）。
	bad := filepath.Join(v2Dir, "pages/shop/p.jpg")
	if err := os.Remove(bad); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte("CORRUPTED"), 0o644); err != nil {
		t.Fatal(err)
	}

	rs = VerifyPackage(v2Dir, m2)
	byDir := map[string]DirResult{}
	for _, r := range rs {
		byDir[r.Dir] = r
	}
	shop, ok := byDir["pages/shop"]
	if !ok {
		t.Fatal("缺少 pages/shop 校验结果")
	}
	if shop.OK {
		t.Fatal("损坏的 pages/shop 必须校验失败")
	}
	hasHashBad := false
	for _, b := range shop.Bad {
		if b.Path == "pages/shop/p.jpg" && b.Reason == "hash" {
			hasHashBad = true
		}
	}
	if !hasHashBad {
		t.Fatalf("应报告 p.jpg 哈希不符: %+v", shop.Bad)
	}
	// 关键断言：坏一个目录，其他目录全部 OK 且各自给出结果。
	for _, dir := range []string{"shell", "pages/home", "assets/js"} {
		r := byDir[dir]
		if !r.OK {
			t.Errorf("目录 %s 不应受 pages/shop 损坏影响: %+v", dir, r)
		}
	}
	if AllDirsOK(rs) {
		t.Fatal("存在坏目录时 AllDirsOK 应为 false")
	}
	if got := FailedDirs(rs); len(got) != 1 || got[0] != "pages/shop" {
		t.Fatalf("失败目录应只有 pages/shop，实为 %v", got)
	}
}

func TestDirResolverFallsBackPerDirectory(t *testing.T) {
	v1Dir, v2Dir, m1, m2 := buildTwoVersionPackages(t)

	// 损坏 v2 的 shop 图片。
	bad := filepath.Join(v2Dir, "pages/shop/p.jpg")
	if err := os.Remove(bad); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte("CORRUPTED"), 0o644); err != nil {
		t.Fatal(err)
	}

	r := NewDirResolver(v2Dir, m2, v1Dir, m1)

	// 健康目录从当前包（v2）解析。
	path, source, err := r.Resolve("pages/home/hero.jpg")
	if err != nil || source != "primary" {
		t.Fatalf("home 图片应从 primary 解析: path=%s source=%s err=%v", path, source, err)
	}
	if b, _ := os.ReadFile(path); string(b) != "home-hero-v1" {
		t.Fatalf("解析到错误内容: %q", string(b))
	}
	// 坏目录逐目录回退到上一好版本 v1（旧 shop 图片指纹与 m1 一致）。
	path, source, err = r.Resolve("pages/shop/p.jpg")
	if err != nil || source != "previous" {
		t.Fatalf("shop 坏目录应回退 previous: path=%s source=%s err=%v", path, source, err)
	}
	if b, _ := os.ReadFile(path); string(b) != "shop-pic-v1" {
		t.Fatalf("回退内容应为 v1 旧图，实为 %q", string(b))
	}
	// 回退只发生在坏目录：shop 的页面文档在 v2 中也变了，但 p.jpg 损坏导致
	// 整个 shop 目录判定不健康，因此同目录 index.html 也走 v1（目录级隔离粒度）。
	path, source, err = r.Resolve("pages/shop/index.html")
	if err != nil || source != "previous" {
		t.Fatalf("shop 目录整体回退: source=%s err=%v", source, err)
	}
	if b, _ := os.ReadFile(path); string(b) != "shop-page-v1" {
		t.Fatalf("应回退到 v1 shop 页面，实为 %q", string(b))
	}

	// 没有旧版本可回退时返回 ErrDirQuarantined。
	onlyNew := NewDirResolver(v2Dir, m2, "", nil)
	_, _, err = onlyNew.Resolve("pages/shop/p.jpg")
	if !errors.Is(err, ErrDirQuarantined) {
		t.Fatalf("无回退应返回 ErrDirQuarantined，实为 %v", err)
	}
}

func TestVerifyDirMissingAndSize(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string][]byte{"a.js": []byte("hello")})
	_, priv := testKeyPair(t)
	m, _ := signedManifestFromTree(t, dir, "p", "1.0.0", 1, priv)
	// 删除文件 -> missing。
	if err := os.Remove(filepath.Join(dir, "a.js")); err != nil {
		t.Fatal(err)
	}
	rs := VerifyPackage(dir, m)
	if rs[0].OK || len(rs[0].Missing) != 1 {
		t.Fatalf("缺文件应校验失败并记录 missing: %+v", rs[0])
	}
	// 重建为不同长度 -> size 不匹配。
	writeFiles(t, dir, map[string][]byte{"a.js": []byte("hi")})
	rs = VerifyPackage(dir, m)
	if rs[0].OK {
		t.Fatal("长度不符应失败")
	}
	foundSize := false
	for _, b := range rs[0].Bad {
		if b.Reason == "size" {
			foundSize = true
		}
	}
	if !foundSize {
		t.Fatalf("应报告 size 不匹配: %+v", rs[0].Bad)
	}
}
