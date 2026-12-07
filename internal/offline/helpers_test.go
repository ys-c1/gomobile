package offline

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var fixedTestTime = time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)

// testKeyPair 生成测试用 Ed25519 密钥。
func testKeyPair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("生成密钥失败: %v", err)
	}
	return pub, priv
}

// writeFiles 在 dir 下按 rel->content 写文件。
func writeFiles(t *testing.T, dir string, files map[string][]byte) {
	t.Helper()
	for rel, b := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, b, 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
}

// signedManifestFromTree 扫描目录、构建并签名清单，返回清单与序列化字节。
func signedManifestFromTree(t *testing.T, root, pkgID, version string, seq int, priv ed25519.PrivateKey) (*Manifest, []byte) {
	t.Helper()
	m, err := BuildSignedManifest(root, pkgID, version, "test-key", seq, fixedTestTime, priv)
	if err != nil {
		t.Fatalf("构建签名清单失败: %v", err)
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	return m, b
}

// blobsFromTree 把清单中每个指纹对应的文件内容装入内存块表。
func blobsFromTree(t *testing.T, m *Manifest, treeDir string) map[Fingerprint][]byte {
	t.Helper()
	out := map[Fingerprint][]byte{}
	for _, e := range m.Files {
		b, err := os.ReadFile(filepath.Join(treeDir, filepath.FromSlash(e.Path)))
		if err != nil {
			t.Fatalf("读取 %s: %v", e.Path, err)
		}
		out[e.SHA256] = b
	}
	return out
}

// scriptedFetcher 在 MemoryFetcher 基础上对指定指纹做截断/篡改。
type scriptedFetcher struct {
	inner       *MemoryFetcher
	truncateSHA map[Fingerprint]int  // 返回前 N 字节（模拟断流/不完整）
	corruptSHA  map[Fingerprint]bool // 翻转首字节（同长度损坏）
	calls       int
}

func (f *scriptedFetcher) Fetch(ctx context.Context, ref BlobRef) (io.ReadCloser, error) {
	f.calls++
	if _, err := f.inner.Fetch(ctx, ref); err != nil {
		return nil, err
	}
	b := f.inner.Blobs[ref.SHA256]
	if n, ok := f.truncateSHA[ref.SHA256]; ok {
		b = b[:n]
	}
	if f.corruptSHA[ref.SHA256] && len(b) > 0 {
		b = append([]byte(nil), b...)
		b[0] ^= 0xFF
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

// 确保 scriptedFetcher 实现 BlobFetcher。
var _ BlobFetcher = (*scriptedFetcher)(nil)
