package offline

import (
	"crypto/ed25519"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// BuildManifestFromTree 扫描本地离线包目录，为每个普通文件计算内容指纹，
// 生成带分目录根的清单（尚未签名）。root 下的相对路径即包内路径。
func BuildManifestFromTree(root, packageID, version string, seq int, now time.Time) (*Manifest, error) {
	if packageID == "" || version == "" || seq <= 0 {
		return nil, fmt.Errorf("%w: packageId/version/seq 不能为空", ErrBadManifest)
	}
	root = filepath.Clean(root)
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("离线包目录不可读: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%w: %s 不是目录", ErrBadManifest, root)
	}

	var files []FileEntry
	err = filepath.WalkDir(root, func(full string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if d.IsDir() {
			return nil
		}
		// 符号链接等非普通文件不纳入指纹清单，避免链接逃逸与不确定性。
		if d.Type()&fs.ModeType != 0 {
			return nil
		}
		rel, err := filepath.Rel(root, full)
		if err != nil {
			return err
		}
		rel, err = SafeRelPath(filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		f, err := os.Open(full)
		if err != nil {
			return err
		}
		fp, n, herr := HashReader(f)
		_ = f.Close()
		if herr != nil {
			return herr
		}
		files = append(files, FileEntry{
			Path:   rel,
			Dir:    DirOf(rel),
			Size:   n,
			SHA256: fp,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })

	return &Manifest{
		Format:    manifestFormatV1,
		PackageID: packageID,
		Version:   version,
		Seq:       seq,
		CreatedAt: now.UTC().Format(time.RFC3339),
		Files:     files,
		Dirs:      BuildDirRoots(files),
	}, nil
}

// BuildSignedManifest 扫描目录并直接用发布私钥签名。
func BuildSignedManifest(root, packageID, version, keyID string, seq int, now time.Time, priv ed25519.PrivateKey) (*Manifest, error) {
	m, err := BuildManifestFromTree(root, packageID, version, seq, now)
	if err != nil {
		return nil, err
	}
	if err := m.Sign(keyID, priv); err != nil {
		return nil, err
	}
	return m, nil
}
