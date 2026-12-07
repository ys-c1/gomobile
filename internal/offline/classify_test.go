package offline

import (
	"testing"
)

func TestPolicyClassify(t *testing.T) {
	p := DefaultPolicy()
	cases := []struct {
		rel      string
		class    ResourceClass
		eligible bool
	}{
		{"shell/index.html", ClassShell, true},
		{"shell/bootstrap.js", ClassShell, true},
		{"pages/home/index.html", ClassPage, true},
		{"pages/shop/p-000.jpg", ClassImage, true},
		{"assets/js/vendor-react.js", ClassScript, true},
		{"assets/css/theme.css", ClassStyle, true},
		{"assets/fonts/font-00.woff2", ClassFont, true},
		{"data/catalog-00.json", ClassData, true},
		{"assets/img/x.webp", ClassImage, true},
		{"assets/media/promo.mp4", ClassMedia, true},
		{"manifest.json", ClassControl, false},
		{"current.json", ClassControl, false},
		{"meta/build-info.txt", ClassControl, false}, // 前缀规则
		{"weird/thing.bin", ClassOther, true},        // 未知类型仍可指纹增量
	}
	for _, c := range cases {
		gotClass, gotEligible := p.Classify(c.rel)
		if gotClass != c.class || gotEligible != c.eligible {
			t.Errorf("Classify(%q) = (%s,%v), want (%s,%v)", c.rel, gotClass, gotEligible, c.class, c.eligible)
		}
	}
}

func TestScanScopeCirclesMustDeltaSet(t *testing.T) {
	dir := t.TempDir()
	files := map[string][]byte{
		"shell/index.html":      []byte("shell"),
		"pages/home/index.html": []byte("home"),
		"pages/shop/a.jpg":      make([]byte, 100),
		"pages/shop/b.jpg":      make([]byte, 200),
		"assets/js/app.js":      []byte("jsjs"),
		"assets/css/a.css":      []byte("css"),
		"assets/fonts/f.woff2":  make([]byte, 50),
		"data/c.json":           []byte(`{}`),
		"manifest.json":         []byte(`{"sig":1}`), // 控制面
	}
	writeFiles(t, dir, files)

	rep, err := ScanScope(dir, DefaultPolicy())
	if err != nil {
		t.Fatalf("ScanScope: %v", err)
	}
	if rep.TotalFiles != len(files) {
		t.Fatalf("总文件数 %d != %d", rep.TotalFiles, len(files))
	}
	if len(rep.Control) != 1 || rep.Control[0].Path != "manifest.json" {
		t.Fatalf("控制面集合错误: %+v", rep.Control)
	}
	if len(rep.MustDelta) != len(files)-1 {
		t.Fatalf("必须增量集合应为 %d 个资源，实为 %d", len(files)-1, len(rep.MustDelta))
	}
	wantBytes := int64(0)
	for p, b := range files {
		if p != "manifest.json" {
			wantBytes += int64(len(b))
		}
	}
	if rep.MustDeltaBytes() != wantBytes || rep.TotalBytes != wantBytes+int64(len(files["manifest.json"])) {
		t.Fatalf("字节统计错误 must=%d total=%d want=%d", rep.MustDeltaBytes(), rep.TotalBytes, wantBytes)
	}
	// 按目录汇总必须包含 pages/shop（坏一个页面目录的隔离单元）。
	var shop *ClassStats
	for i := range rep.ByDir {
		if rep.ByDir[i].Class == "pages/shop" {
			shop = &rep.ByDir[i]
		}
	}
	if shop == nil || shop.Files != 2 || shop.Bytes != 300 {
		t.Fatalf("pages/shop 目录汇总错误: %+v", shop)
	}
	// 每个 MustDelta 条目都带合法指纹。
	for _, e := range rep.MustDelta {
		if !e.SHA256.Valid() || !e.DeltaEligible {
			t.Errorf("条目 %s 指纹/资格异常: %+v", e.Path, e)
		}
	}
}
