package offline

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// Store 是离线包在设备上的本地存储布局：
//
//	<root>/cas/<aa>/<sha256>      内容寻址块库（只存校验通过的不可变内容）
//	<root>/pkgs/v<seq>-<ver>/     已提交版本的物化包目录（资源文件硬链接到 CAS）
//	<root>/pkgs/.stage-<id>/      升级暂存目录（校验通过后原子 rename 为正式版本目录）
//	<root>/state.json             当前/上一版本指针（temp+rename 原子切换）
//
// 切换提交点是 state.json 的原子替换：在此之前当前包始终是旧版本，
// 任何下载/校验失败都只留下可清理的暂存与 CAS 块，绝不会替换旧包。
type Store struct {
	root      string
	casDir    string
	pkgsDir   string
	statePath string
}

// Pointer 是一个已提交版本的定位指针。
type Pointer struct {
	Version     string      `json:"version"`
	Seq         int         `json:"seq"`
	Digest      Fingerprint `json:"manifestDigest"`
	PkgDir      string      `json:"pkgDir"`
	CommittedAt time.Time   `json:"committedAt"`
}

// State 是 state.json 的内容：Current 为离线首启使用的包，
// Previous 为上一好版本，供分目录损坏时逐目录回退。
type State struct {
	Current  *Pointer `json:"current,omitempty"`
	Previous *Pointer `json:"previous,omitempty"`
}

var safeNameRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// OpenStore 打开（必要时创建）本地存储，并清理上次崩溃残留的暂存目录。
func OpenStore(root string) (*Store, error) {
	if root == "" {
		return nil, errors.New("offline: Store root 为空")
	}
	s := &Store{
		root:      root,
		casDir:    filepath.Join(root, "cas"),
		pkgsDir:   filepath.Join(root, "pkgs"),
		statePath: filepath.Join(root, "state.json"),
	}
	for _, d := range []string{root, s.casDir, s.pkgsDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, fmt.Errorf("创建存储目录 %s: %w", d, err)
		}
	}
	// 暂存目录都是本次进程的临时产物；崩溃残留直接清理。
	entries, err := os.ReadDir(s.pkgsDir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() && len(e.Name()) > 6 && e.Name()[:6] == ".stage" {
			_ = os.RemoveAll(filepath.Join(s.pkgsDir, e.Name()))
		}
	}
	return s, nil
}

// Root 返回存储根目录。
func (s *Store) Root() string { return s.root }

// CASPath 返回指纹块在 CAS 中的路径（两级分桶，避免单目录海量文件）。
func (s *Store) CASPath(fp Fingerprint) string {
	f := string(fp)
	return filepath.Join(s.casDir, f[:2], f[2:])
}

// HasBlob 报告 CAS 中是否已有该完整指纹块。
func (s *Store) HasBlob(fp Fingerprint) bool {
	_, err := os.Stat(s.CASPath(fp))
	return err == nil
}

// State 读取当前指针状态；文件不存在时返回空状态。
func (s *Store) State() (*State, error) {
	b, err := os.ReadFile(s.statePath)
	if err != nil {
		if os.IsNotExist(err) {
			return &State{}, nil
		}
		return nil, err
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("state.json 损坏: %w", err)
	}
	return &st, nil
}

// CurrentManifest 读取当前指针所指包内的清单（含签名）。
func (s *Store) CurrentManifest() (*Manifest, *Pointer, error) {
	st, err := s.State()
	if err != nil {
		return nil, nil, err
	}
	if st.Current == nil {
		return nil, nil, nil
	}
	m, err := LoadManifest(st.Current.PkgDir)
	if err != nil {
		return nil, st.Current, err
	}
	return m, st.Current, nil
}

// LoadManifest 读取并解析某包目录下的 manifest.json。
func LoadManifest(pkgDir string) (*Manifest, error) {
	b, err := os.ReadFile(filepath.Join(pkgDir, "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("读取包清单: %w", err)
	}
	return ParseManifest(b)
}

// PutBlob 把一个资源流写入 CAS：先落临时文件，边写边算指纹，
// 长度与指纹都匹配后才原子 rename 到正式 CAS 路径。
// 任何不完整/不匹配都会删除临时文件并返回错误——CAS 中不会出现半截块。
// 返回实际写入字节数。
func (s *Store) PutBlob(r io.Reader, want Fingerprint, wantSize int64) (int64, error) {
	if !want.Valid() {
		return 0, fmt.Errorf("%w: 目标指纹非法", ErrBadManifest)
	}
	dst := s.CASPath(want)
	if _, err := os.Stat(dst); err == nil {
		// 已存在同指纹块：调用方本应先 HasBlob；这里兜底直接消费流。
		n, err := io.Copy(io.Discard, r)
		return n, err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return 0, err
	}
	tmp, err := os.CreateTemp(s.casDir, "tmp-blob-*")
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), r)
	if err != nil {
		_ = tmp.Close()
		return n, fmt.Errorf("下载块 %s 中断: %w", want, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return n, err
	}
	if err := tmp.Close(); err != nil {
		return n, err
	}
	if n != wantSize {
		return n, fmt.Errorf("%w: 块 %s 长度不符 expected=%d actual=%d",
			ErrIncompleteDownload, want, wantSize, n)
	}
	got := Fingerprint(hex.EncodeToString(h.Sum(nil)))
	if got != want {
		return n, fmt.Errorf("%w: 块 %s 指纹不符 expected=%s actual=%s",
			ErrBadHash, want, want, got)
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return n, err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return n, err
	}
	cleanup = false
	return n, nil
}

// BeginStaging 在 pkgs 下创建唯一暂存目录，返回路径与清理函数。
func (s *Store) BeginStaging() (string, func(), error) {
	dir, err := os.MkdirTemp(s.pkgsDir, ".stage-*")
	if err != nil {
		return "", nil, err
	}
	return dir, func() { _ = os.RemoveAll(dir) }, nil
}

// PkgDir 返回某版本清单对应的正式包目录路径（不保证已存在）。
func (s *Store) PkgDir(m *Manifest) string {
	name := fmt.Sprintf("v%d-%s", m.Seq, safeNameRe.ReplaceAllString(m.Version, "_"))
	return filepath.Join(s.pkgsDir, name)
}

// MaterializeTree 按清单把 CAS 块以硬链接方式物化到 pkgDir：
// 每个 <pkgDir>/<Path> 指向 CAS 中的不可变内容（同文件系统硬链接，不占额外数据块）；
// 不支持硬链接时回退为拷贝。调用前 pkgDir 应为全新空目录。
func (s *Store) MaterializeTree(pkgDir string, m *Manifest) error {
	for _, e := range m.Files {
		src := s.CASPath(e.SHA256)
		dst := filepath.Join(pkgDir, filepath.FromSlash(e.Path))
		if err := linkOrCopy(src, dst); err != nil {
			return fmt.Errorf("物化 %s: %w", e.Path, err)
		}
	}
	return nil
}

// WriteManifest 把清单（含签名）写入包目录 manifest.json。
func WriteManifest(pkgDir string, m *Manifest) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(pkgDir, "manifest-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, filepath.Join(pkgDir, "manifest.json"))
}

// Commit 把已校验的暂存目录原子发布为正式版本目录，并原子切换 state.json。
// 这是升级的提交点：成功后 Current 指向新版本，旧 Current 收为 Previous。
func (s *Store) Commit(m *Manifest, stageDir string) (*Pointer, error) {
	final := s.PkgDir(m)
	if _, err := os.Stat(final); err == nil {
		return nil, fmt.Errorf("目标版本目录已存在: %s", final)
	}
	if err := os.Rename(stageDir, final); err != nil {
		return nil, fmt.Errorf("发布包目录失败: %w", err)
	}

	st, err := s.State()
	if err != nil {
		return nil, err
	}
	ptr := &Pointer{
		Version:     m.Version,
		Seq:         m.Seq,
		Digest:      m.Digest(),
		PkgDir:      final,
		CommittedAt: time.Now().UTC(),
	}
	newState := &State{Current: ptr}
	if st.Current != nil && st.Current.Seq != m.Seq {
		newState.Previous = st.Current
	} else if st.Previous != nil {
		newState.Previous = st.Previous
	}
	if err := s.writeState(newState); err != nil {
		return nil, fmt.Errorf("切换指针失败（包目录已就位，当前指针未变）: %w", err)
	}
	return ptr, nil
}

// SeedCurrentFromTree 把一个外部已发布版本目录作为「设备上已安装的当前版本」
// 导入存储：硬链接物化到正式包目录，并把全部内容补进 CAS（同样硬链接，
// 不复制数据块），最后写入 state 指针。供首装/演示/测试构造旧版本状态。
func (s *Store) SeedCurrentFromTree(m *Manifest, treeDir string) (*Pointer, error) {
	if _, err := os.Stat(treeDir); err != nil {
		return nil, err
	}
	final := s.PkgDir(m)
	if err := os.MkdirAll(final, 0o755); err != nil {
		return nil, err
	}
	for _, e := range m.Files {
		src := filepath.Join(treeDir, filepath.FromSlash(e.Path))
		dst := filepath.Join(final, filepath.FromSlash(e.Path))
		if err := linkOrCopy(src, dst); err != nil {
			return nil, fmt.Errorf("种子安装 %s: %w", e.Path, err)
		}
		casDst := s.CASPath(e.SHA256)
		if _, err := os.Stat(casDst); os.IsNotExist(err) {
			if err := os.MkdirAll(filepath.Dir(casDst), 0o755); err != nil {
				return nil, err
			}
			if err := os.Link(src, casDst); err != nil {
				// 跨设备或不支持硬链接时回退拷贝，保证 CAS 完整。
				if cerr := copyFile(src, casDst); cerr != nil {
					return nil, fmt.Errorf("CAS 导入 %s: %w", e.Path, cerr)
				}
			}
		}
	}
	if err := WriteManifest(final, m); err != nil {
		return nil, err
	}
	st, err := s.State()
	if err != nil {
		return nil, err
	}
	ptr := &Pointer{
		Version:     m.Version,
		Seq:         m.Seq,
		Digest:      m.Digest(),
		PkgDir:      final,
		CommittedAt: time.Now().UTC(),
	}
	newState := &State{Current: ptr}
	if st.Current != nil {
		newState.Previous = st.Current
	}
	if err := s.writeState(newState); err != nil {
		return nil, err
	}
	return ptr, nil
}

func (s *Store) writeState(st *State) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.root, "state-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpName, s.statePath); err != nil {
		return err
	}
	syncDir(s.root)
	return nil
}

// linkOrCopy 优先硬链接（同文件系统零拷贝），失败回退普通拷贝。
func linkOrCopy(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Link(src, dst); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		// 硬链接不被支持（如跨设备/某些文件系统）时回退拷贝。
		if err := copyFile(src, dst); err != nil {
			return err
		}
		return nil
	}
	return copyFile(src, dst)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}
