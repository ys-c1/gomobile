package offline

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"testing"
)

// memManifest 用 path->content 快速构造一份清单（自动算指纹与目录根）。
func memManifest(pkg, version string, seq int, contents map[string]string) *Manifest {
	var files []FileEntry
	for p, c := range contents {
		files = append(files, FileEntry{
			Path: p, Dir: DirOf(p), Size: int64(len(c)), SHA256: FingerprintOf([]byte(c)),
		})
	}
	m := &Manifest{Format: 1, PackageID: pkg, Version: version, Seq: seq, Files: files}
	m.Dirs = BuildDirRoots(m.Files)
	return m
}

func TestBuildDeltaFingerprintDiff(t *testing.T) {
	m1 := memManifest("p", "1.0.0", 1, map[string]string{
		"shell/index.html": "v1-shell",
		"pages/home/a.jpg": "img-a-v1",
		"assets/js/app.js": "js-v1",
		"old/removed.txt":  "bye",
	})
	m2 := memManifest("p", "1.1.0", 2, map[string]string{
		"shell/index.html": "v1-shell",         // 未变
		"pages/home/a.jpg": "img-a-v2-changed", // 内容变
		"assets/js/app.js": "js-v2",            // 内容变
		"pages/shop/b.jpg": "new-shop-image",   // 新增
		// old/removed.txt 已删除
	})
	d := BuildDelta(m1, m2)
	if d.BaseVersion != "1.0.0" || d.TargetVersion != "1.1.0" || d.TargetDigest != m2.Digest() {
		t.Fatalf("增量元数据错误: %+v", d)
	}
	byPath := map[string]Change{}
	for _, c := range d.Changes {
		byPath[c.Path] = c
	}
	if len(d.Changes) != 4 { // 3 upsert + 1 remove
		t.Fatalf("变更数应为 4，实为 %d: %+v", len(d.Changes), d.Changes)
	}
	for _, p := range []string{"pages/home/a.jpg", "assets/js/app.js", "pages/shop/b.jpg"} {
		c, ok := byPath[p]
		if !ok || c.Action != ChangeUpsert || c.Entry == nil {
			t.Errorf("缺少 upsert %s", p)
		}
	}
	if c := byPath["old/removed.txt"]; c.Action != ChangeRemove {
		t.Errorf("old/removed.txt 应为 remove，实为 %+v", c)
	}
	if _, ok := byPath["shell/index.html"]; ok {
		t.Error("内容未变的文件不应出现在增量中")
	}
	blobs := d.RequiredBlobs()
	if len(blobs) != 3 || d.RequiredBytes() !=
		int64(len("img-a-v2-changed")+len("js-v2")+len("new-shop-image")) {
		t.Fatalf("去重后块/字节不对: %d 块 %d 字节", len(blobs), d.RequiredBytes())
	}
}

func TestRequiredBlobsDedupSameContent(t *testing.T) {
	// 两个路径内容完全相同：指纹相同，只下载一个块。
	m1 := memManifest("p", "1.0.0", 1, map[string]string{"a.js": "same"})
	m2 := memManifest("p", "1.1.0", 2, map[string]string{
		"a.js":      "same-new",
		"b-copy.js": "same-new",
		"c.js":      "other",
	})
	d := BuildDelta(m1, m2)
	blobs := d.RequiredBlobs()
	if len(blobs) != 2 { // same-new 一块 + other 一块
		t.Fatalf("相同指纹应去重为 2 块，实为 %d", len(blobs))
	}
	seen := map[Fingerprint]bool{}
	for _, e := range blobs {
		if seen[e.SHA256] {
			t.Fatal("RequiredBlobs 仍有重复指纹")
		}
		seen[e.SHA256] = true
	}
}

func TestDeltaSignVerifyAndParse(t *testing.T) {
	_, priv := testKeyPair(t)
	m1 := memManifest("p", "1.0.0", 1, map[string]string{"a": "1"})
	m2 := memManifest("p", "1.1.0", 2, map[string]string{"a": "2"})
	d := BuildDelta(m1, m2)
	if err := d.Sign("k", priv); err != nil {
		t.Fatal(err)
	}
	pub := priv.Public().(ed25519.PublicKey)
	if err := d.Verify(pub); err != nil {
		t.Fatalf("增量验签失败: %v", err)
	}
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseDelta(raw)
	if err != nil {
		t.Fatalf("ParseDelta: %v", err)
	}
	if err := parsed.Verify(pub); err != nil {
		t.Fatalf("解析后增量验签失败: %v", err)
	}
	bad := *parsed
	bad.TargetVersion = "9.9.9"
	if err := bad.Verify(pub); !errors.Is(err, ErrDeltaSignature) {
		t.Fatalf("篡改增量应返回 ErrDeltaSignature，实为 %v", err)
	}
}

func TestMergeDeltasCollapsesIntermediate(t *testing.T) {
	// 同一文件 a.js 在 v1->v2->v3 被改两次：链式合并后只保留 v3 最终指纹，
	// v2 的中间块不应进入下载集。
	m1 := memManifest("p", "1.0.0", 1, map[string]string{"a.js": "content-v1", "b.js": "stable"})
	m2 := memManifest("p", "1.1.0", 2, map[string]string{"a.js": "content-v2-intermediate", "b.js": "stable", "c.js": "c2"})
	m3 := memManifest("p", "1.2.0", 3, map[string]string{"a.js": "content-v3-final", "b.js": "stable", "c.js": "c3"})

	d12 := BuildDelta(m1, m2)
	d23 := BuildDelta(m2, m3)
	d13Direct := BuildDelta(m1, m3)

	merged, err := MergeDeltas(d12, d23)
	if err != nil {
		t.Fatalf("MergeDeltas: %v", err)
	}
	if merged.BaseVersion != "1.0.0" || merged.TargetVersion != "1.2.0" ||
		merged.BaseSeq != 1 || merged.TargetSeq != 3 || merged.TargetDigest != m3.Digest() {
		t.Fatalf("合并增量元数据错误: %+v", merged)
	}
	if !ChangesEqual(merged.Changes, d13Direct.Changes) {
		t.Fatalf("链式合并结果必须等于直接 v1->v3 增量\nmerged=%+v\ndirect=%+v", merged.Changes, d13Direct.Changes)
	}
	// 合并后的块集只含最终态：a.js=v3、c.js=c3；不含 v2 中间内容。
	mergedBlobs := merged.RequiredBlobs()
	wantFinal := map[Fingerprint]bool{
		FingerprintOf([]byte("content-v3-final")): true,
		FingerprintOf([]byte("c3")):               true,
	}
	if len(mergedBlobs) != 2 {
		t.Fatalf("合并后应只下载 2 个最终块，实为 %d: %+v", len(mergedBlobs), mergedBlobs)
	}
	for _, e := range mergedBlobs {
		if !wantFinal[e.SHA256] {
			t.Errorf("合并下载集混入非最终块: %s (%s)", e.Path, e.SHA256)
		}
	}
	// 朴素拼接两条链（不折叠）会把中间块也计入，字节更多——这正是合并要避免的浪费。
	naiveBytes := d12.RequiredBytes() + d23.RequiredBytes()
	mergedBytes := merged.RequiredBytes()
	if naiveBytes <= mergedBytes {
		t.Fatalf("朴素链字节 %d 应大于折叠合并字节 %d", naiveBytes, mergedBytes)
	}
}

func TestMergeDeltasRemoveAndReadd(t *testing.T) {
	m1 := memManifest("p", "1.0.0", 1, map[string]string{"x.js": "x1", "y.js": "y1"})
	m2 := memManifest("p", "1.1.0", 2, map[string]string{"y.js": "y1"})               // x 被删
	m3 := memManifest("p", "1.2.0", 3, map[string]string{"x.js": "x3", "y.js": "y2"}) // x 以新内容回归
	d12 := BuildDelta(m1, m2)
	d23 := BuildDelta(m2, m3)
	merged, err := MergeDeltas(d12, d23)
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]Change{}
	for _, c := range merged.Changes {
		byPath[c.Path] = c
	}
	// x 先删后增 -> 最终 upsert（新指纹），不应残留 remove。
	if c, ok := byPath["x.js"]; !ok || c.Action != ChangeUpsert || c.Entry == nil ||
		c.Entry.SHA256 != FingerprintOf([]byte("x3")) {
		t.Fatalf("x.js 应折叠为 v3 upsert: %+v", c)
	}
	if c := byPath["y.js"]; c.Action != ChangeUpsert || c.Entry.SHA256 != FingerprintOf([]byte("y2")) {
		t.Fatalf("y.js 应为 v2->v3 upsert: %+v", c)
	}
}

func TestMergeDeltasRejectsGapAndBad(t *testing.T) {
	m1 := memManifest("p", "1.0.0", 1, map[string]string{"a": "1"})
	m2 := memManifest("p", "1.1.0", 2, map[string]string{"a": "2"})
	m3 := memManifest("p", "1.2.0", 3, map[string]string{"a": "3"})
	m4 := memManifest("p", "1.4.0", 4, map[string]string{"a": "4"})
	d12 := BuildDelta(m1, m2)
	d34 := BuildDelta(m3, m4) // baseSeq=3，与 d12 的 targetSeq=2 之间缺 v2->v3 链
	if _, err := MergeDeltas(d12, d34); !errors.Is(err, ErrDeltaChain) {
		t.Fatalf("seq 不连续应报 ErrDeltaChain，实为 %v", err)
	}
	// 连续链 1->2 + 2->4（后者本身是跨版本累计增量）可以合并。
	d24 := BuildDelta(m2, m4)
	if _, err := MergeDeltas(d12, d24); err != nil {
		t.Fatalf("连续链合并不应报错: %v", err)
	}
	if _, err := MergeDeltas(); !errors.Is(err, ErrDeltaChain) {
		t.Fatal("空链应报错")
	}
	otherPkg := BuildDelta(memManifest("q", "1.0.0", 1, map[string]string{"a": "1"}),
		memManifest("q", "1.1.0", 2, map[string]string{"a": "2"}))
	if _, err := MergeDeltas(d12, otherPkg); !errors.Is(err, ErrDeltaChain) {
		t.Fatalf("PackageID 不一致应报错，实为 %v", err)
	}
}
