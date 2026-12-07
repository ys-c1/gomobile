package offline

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// Fingerprint 是资源内容的 SHA-256 指纹（小写 hex）。
// 指纹只取决于内容，与文件名、版本号无关：同名文件内容不变则指纹不变，
// 不同路径的相同内容共享同一个指纹，这是内容指纹增量下发的根基。
type Fingerprint string

// FingerprintOf 计算一段字节的指纹。
func FingerprintOf(b []byte) Fingerprint {
	sum := sha256.Sum256(b)
	return Fingerprint(hex.EncodeToString(sum[:]))
}

// HashReader 边读边算指纹，返回指纹与实际字节数。
func HashReader(r io.Reader) (Fingerprint, int64, error) {
	h := sha256.New()
	n, err := io.Copy(h, r)
	if err != nil {
		return "", n, err
	}
	return Fingerprint(hex.EncodeToString(h.Sum(nil))), n, nil
}

// Valid 报告指纹格式是否合法（64 位小写 hex）。
func (f Fingerprint) Valid() bool {
	if len(f) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(string(f))
	return err == nil
}

func (f Fingerprint) String() string { return string(f) }

// 清单与校验相关的哨兵错误。
var (
	// ErrBadManifest 清单结构或路径不合法。
	ErrBadManifest = errors.New("offline: 非法清单")
	// ErrUnsignedManifest 清单缺少签名。
	ErrUnsignedManifest = errors.New("offline: 清单未签名")
	// ErrBadSignature 签名校验失败（清单被篡改或密钥不匹配）。
	ErrBadSignature = errors.New("offline: 清单签名校验失败")
	// ErrBadKey 公钥/私钥长度不对。
	ErrBadKey = errors.New("offline: 错误的 Ed25519 密钥")
	// ErrPathUnsafe 包内路径越界或为绝对路径。
	ErrPathUnsafe = errors.New("offline: 不安全的包内路径")
)

// FileEntry 是清单中一个资源文件的指纹条目。
type FileEntry struct {
	// Path 包内相对路径，使用 "/" 分隔，如 pages/shop/p-000.jpg。
	Path string `json:"path"`
	// Dir 校验单元（分目录），由 DirOf 归并，如 pages/shop、assets/js。
	Dir string `json:"dir"`
	// Size 内容字节数，下载后先比对长度再比对指纹。
	Size int64 `json:"size"`
	// SHA256 内容指纹。
	SHA256 Fingerprint `json:"sha256"`
}

// DirRoot 是一个分目录的完整性根：目录内全部条目按路径规范排序后，
// 对 "path\tsha256\tsize\n" 行序列求 SHA-256。
type DirRoot struct {
	Path  string      `json:"path"`
	Root  Fingerprint `json:"root"`
	Files int         `json:"files"`
	Bytes int64       `json:"bytes"`
}

// Manifest 是某个离线包版本的完整资源清单（权威对账依据）。
// 清单本身用发布方 Ed25519 私钥签名，客户端内置公钥即可离线验签，
// 不需要任何网络往返。
type Manifest struct {
	// Format 清单格式版本，当前为 1。
	Format int `json:"format"`
	// PackageID 离线包标识，如 "app-pages"。
	PackageID string `json:"packageId"`
	// Version 人类可读版本，如 "1.2.0"。
	Version string `json:"version"`
	// Seq 单调递增的版本序号，跨版本合并/跳级时比较用。
	Seq int `json:"seq"`
	// CreatedAt 构建时间（RFC3339）。
	CreatedAt string `json:"createdAt"`
	// Files 全部资源条目，按 Path 排序。
	Files []FileEntry `json:"files"`
	// Dirs 分目录根，按 Path 排序。
	Dirs []DirRoot `json:"dirs"`

	// SignerKeyID 签名密钥标识（路由/轮换用，参与签名体）。
	SignerKeyID string `json:"signerKeyId,omitempty"`
	// Signature 对 bodyBytes() 的 Ed25519 签名，不参与被签名体。
	Signature []byte `json:"signature,omitempty"`
}

const manifestFormatV1 = 1

// DirOf 返回资源文件所属的分目录校验单元，即包内相对路径的父目录：
//   - shell/index.html            => shell
//   - pages/home/index.html       => pages/home（每个页面目录独立校验，坏一个页面不牵连其他页面）
//   - pages/shop/p-000.jpg       => pages/shop
//   - assets/js/app.js           => assets/js
//   - assets/js/vendor/react.js  => assets/js/vendor（更深目录是更细的隔离单元）
//   - data/catalog-00.json       => data
//   - 包根文件 README.md           => "."（包根单元）
//
// 目录根哈希按该目录内的直接条目计算；每个目录独立给出校验结论。
func DirOf(rel string) string {
	rel = filepath.ToSlash(rel)
	rel = strings.TrimPrefix(rel, "./")
	if i := strings.LastIndex(rel, "/"); i >= 0 {
		return rel[:i]
	}
	return "."
}

// SafeRelPath 校验并规范化包内相对路径，拒绝绝对路径与 ".." 越界。
func SafeRelPath(rel string) (string, error) {
	rel = strings.ReplaceAll(rel, `\`, "/")
	rel = strings.TrimSpace(rel)
	if rel == "" || strings.HasPrefix(rel, "/") {
		return "", fmt.Errorf("%w: %q", ErrPathUnsafe, rel)
	}
	clean := path.Clean(rel)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("%w: %q", ErrPathUnsafe, rel)
	}
	return clean, nil
}

// bodyBytes 返回被签名/被摘要的规范字节：结构字段顺序固定，
// json.Marshal 对结构体按声明顺序输出，因此同一清单任意次序列化结果一致。
func (m *Manifest) bodyBytes() []byte {
	c := *m
	c.Signature = nil
	b, err := json.Marshal(&c)
	if err != nil {
		// 清单只含可序列化的基本类型，理论上不会失败。
		panic(fmt.Sprintf("offline: manifest 序列化失败: %v", err))
	}
	return b
}

// Digest 返回清单主体的内容指纹（不含签名），用于把增量清单绑定到目标完整清单。
func (m *Manifest) Digest() Fingerprint {
	return FingerprintOf(m.bodyBytes())
}

// Sign 用发布方私钥签名清单。
func (m *Manifest) Sign(keyID string, priv ed25519.PrivateKey) error {
	if len(priv) != ed25519.PrivateKeySize {
		return fmt.Errorf("%w: 私钥长度 %d", ErrBadKey, len(priv))
	}
	if m.Format == 0 {
		m.Format = manifestFormatV1
	}
	m.SignerKeyID = keyID
	m.Signature = ed25519.Sign(priv, m.bodyBytes())
	return nil
}

// Verify 用内置（钉扎）公钥离线验签。
func (m *Manifest) Verify(pub ed25519.PublicKey) error {
	if len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: 公钥长度 %d", ErrBadKey, len(pub))
	}
	if len(m.Signature) == 0 {
		return ErrUnsignedManifest
	}
	if !ed25519.Verify(pub, m.bodyBytes(), m.Signature) {
		return fmt.Errorf("%w: version=%s seq=%d", ErrBadSignature, m.Version, m.Seq)
	}
	return nil
}

// ParseManifest 解析清单字节并做结构校验（不验签）。
func ParseManifest(b []byte) (*Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%w: JSON 解析: %v", ErrBadManifest, err)
	}
	if err := m.validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

func (m *Manifest) validate() error {
	if m.Format != manifestFormatV1 {
		return fmt.Errorf("%w: 不支持的 format=%d", ErrBadManifest, m.Format)
	}
	if m.PackageID == "" || m.Version == "" || m.Seq <= 0 {
		return fmt.Errorf("%w: packageId/version/seq 不能为空", ErrBadManifest)
	}
	seen := map[string]bool{}
	for i := range m.Files {
		e := &m.Files[i]
		clean, err := SafeRelPath(e.Path)
		if err != nil {
			return err
		}
		e.Path = clean
		if e.Dir == "" {
			e.Dir = DirOf(clean)
		}
		if e.Size < 0 || !e.SHA256.Valid() {
			return fmt.Errorf("%w: 条目 %s 指纹/尺寸非法", ErrBadManifest, e.Path)
		}
		if seen[e.Path] {
			return fmt.Errorf("%w: 重复路径 %s", ErrBadManifest, e.Path)
		}
		seen[e.Path] = true
	}
	sort.Slice(m.Files, func(i, j int) bool { return m.Files[i].Path < m.Files[j].Path })
	return nil
}

// DirRootOf 计算一组同目录条目对应的目录根。条目会按 Path 规范排序。
func DirRootOf(entries []FileEntry) DirRoot {
	es := append([]FileEntry(nil), entries...)
	sort.Slice(es, func(i, j int) bool { return es[i].Path < es[j].Path })
	var b strings.Builder
	var bytes int64
	for _, e := range es {
		fmt.Fprintf(&b, "%s\t%s\t%d\n", e.Path, e.SHA256, e.Size)
		bytes += e.Size
	}
	dir := ""
	if len(es) > 0 {
		dir = es[0].Dir
	}
	return DirRoot{Path: dir, Root: FingerprintOf([]byte(b.String())), Files: len(es), Bytes: bytes}
}

// BuildDirRoots 按 Dir 聚合条目并生成排序后的目录根列表。
func BuildDirRoots(files []FileEntry) []DirRoot {
	groups := map[string][]FileEntry{}
	for _, e := range files {
		e.Dir = DirOf(e.Path)
		groups[e.Dir] = append(groups[e.Dir], e)
	}
	roots := make([]DirRoot, 0, len(groups))
	for dir, es := range groups {
		r := DirRootOf(es)
		r.Path = dir
		roots = append(roots, r)
	}
	sort.Slice(roots, func(i, j int) bool { return roots[i].Path < roots[j].Path })
	return roots
}
