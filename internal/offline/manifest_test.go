package offline

import (
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"testing"
)

func TestDirOf(t *testing.T) {
	cases := map[string]string{
		"shell/index.html":          "shell",
		"shell/bootstrap.js":        "shell",
		"pages/home/index.html":     "pages/home",
		"pages/shop/p-000.jpg":      "pages/shop",
		"pages/shop/img/sub/x.png":  "pages/shop/img/sub",
		"assets/js/vendor/react.js": "assets/js/vendor",
		"assets/img/shared-001.jpg": "assets/img",
		"assets/fonts/f.woff2":      "assets/fonts",
		"data/catalog-00.json":      "data",
		"README.md":                 ".",
	}
	for in, want := range cases {
		if got := DirOf(in); got != want {
			t.Errorf("DirOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSafeRelPath(t *testing.T) {
	good := []string{"pages/home/index.html", "assets/js/a.js", "./shell/x.html", "a/b/../c.js"}
	for _, p := range good {
		if _, err := SafeRelPath(p); err != nil {
			t.Errorf("路径 %q 应合法: %v", p, err)
		}
	}
	bad := []string{"", "/etc/passwd", "../escape.js", "pages/../../x", "a/../../../x"}
	for _, p := range bad {
		if _, err := SafeRelPath(p); err == nil {
			t.Errorf("路径 %q 应被拒绝", p)
		}
	}
}

func TestManifestSignVerifyAndTamper(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string][]byte{
		"shell/index.html": []byte("<html>shell</html>"),
		"pages/home/a.jpg": make([]byte, 4096),
		"assets/js/app.js": []byte("console.log(1)"),
		"assets/css/a.css": []byte("body{}"),
	})
	pub, priv := testKeyPair(t)
	m, raw := signedManifestFromTree(t, dir, "pkg", "1.0.0", 1, priv)

	if err := m.Verify(pub); err != nil {
		t.Fatalf("正确签名验签失败: %v", err)
	}
	parsed, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if err := parsed.Verify(pub); err != nil {
		t.Fatalf("原始清单字节验签失败: %v", err)
	}
	otherPub, _ := testKeyPair(t)
	if err := m.Verify(otherPub); err == nil {
		t.Fatal("用其他公钥验签应失败")
	}
	tampered := *m
	tampered.Version = "9.9.9"
	if err := tampered.Verify(pub); err == nil {
		t.Fatal("篡改版本号后验签应失败")
	}
	unsigned := &Manifest{Format: 1, PackageID: "p", Version: "1", Seq: 1}
	if err := unsigned.Verify(pub); err != ErrUnsignedManifest {
		t.Fatalf("无签名应返回 ErrUnsignedManifest，实为 %v", err)
	}
	dirs := map[string]bool{}
	for _, dr := range m.Dirs {
		if !dr.Root.Valid() {
			t.Errorf("目录根非法: %s", dr.Path)
		}
		dirs[dr.Path] = true
	}
	for _, want := range []string{"shell", "pages/home", "assets/js", "assets/css"} {
		if !dirs[want] {
			t.Errorf("缺少目录根 %s；实际 %v", want, dirs)
		}
	}
	if m.Files[0].Path != "assets/css/a.css" {
		t.Fatalf("文件未按路径排序: %s", m.Files[0].Path)
	}
}

func TestManifestDigestChangesWithVersion(t *testing.T) {
	_, priv := testKeyPair(t)
	m1 := &Manifest{Format: 1, PackageID: "p", Version: "1.0.0", Seq: 1,
		Files: []FileEntry{{Path: "a.js", Dir: "assets/js", Size: 3, SHA256: FingerprintOf([]byte("abc"))}}}
	if err := m1.Sign("k1", priv); err != nil {
		t.Fatal(err)
	}
	d1 := m1.Digest()
	if !d1.Valid() {
		t.Fatal("digest 应为合法指纹")
	}
	m2 := *m1
	m2.Version = "1.0.1"
	m2.Seq = 2
	if m2.Digest() == d1 {
		t.Fatal("版本变化后清单摘要必须变化")
	}
}

func TestParseManifestRejectsBad(t *testing.T) {
	validHash := strings.Repeat("a", 64)
	cases := [][]byte{
		[]byte(`{not json`),
		[]byte(`{"format":9,"packageId":"p","version":"1","seq":1,"files":[]}`),
		[]byte(`{"format":1,"packageId":"","version":"1","seq":1,"files":[]}`),
		[]byte(`{"format":1,"packageId":"p","version":"1","seq":1,"files":[{"path":"../x","size":1,"sha256":"` + validHash + `"}]}`),
		[]byte(`{"format":1,"packageId":"p","version":"1","seq":1,"files":[{"path":"a","size":1,"sha256":"zz"}]}`),
	}
	for _, raw := range cases {
		if _, err := ParseManifest(raw); err == nil {
			t.Errorf("非法清单应被拒绝: %s", string(raw))
		}
	}
}

func TestManifestCanonicalBodyStable(t *testing.T) {
	_, priv := testKeyPair(t)
	mk := func() *Manifest {
		m := &Manifest{Format: 1, PackageID: "p", Version: "1.0.0", Seq: 1,
			Files: []FileEntry{{Path: "a", Dir: "x", Size: 1, SHA256: FingerprintOf([]byte("a"))}}}
		if err := m.Sign("k", priv); err != nil {
			t.Fatal(err)
		}
		return m
	}
	if mk().Digest() != mk().Digest() {
		t.Fatal("相同清单的签名体摘要必须稳定")
	}
	// 序列化往返后签名仍可验。
	m := mk()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseManifest(b)
	if err != nil {
		t.Fatal(err)
	}
	pub := priv.Public().(ed25519.PublicKey)
	if err := parsed.Verify(pub); err != nil {
		t.Fatalf("往返后验签失败: %v", err)
	}
}
