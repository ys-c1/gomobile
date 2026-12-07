package offline

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// 分目录校验相关错误。
var (
	// ErrDirQuarantined 目录校验失败且无可用回退版本。
	ErrDirQuarantined = errors.New("offline: 目录未通过完整性校验")
)

// FileMismatch 记录单个文件的校验失败原因。
type FileMismatch struct {
	Path     string      `json:"path"`
	Reason   string      `json:"reason"` // missing | size | hash
	Expected Fingerprint `json:"expected,omitempty"`
	Actual   Fingerprint `json:"actual,omitempty"`
}

// DirResult 是一个分目录校验单元的结果。
// 校验按目录独立进行：任何一个目录失败都不会中断/否决其他目录的结果。
type DirResult struct {
	Dir          string         `json:"dir"`
	OK           bool           `json:"ok"`
	ExpectedRoot Fingerprint    `json:"expectedRoot"`
	ActualRoot   Fingerprint    `json:"actualRoot"`
	Files        int            `json:"files"`
	Bytes        int64          `json:"bytes"`
	Missing      []string       `json:"missing,omitempty"`
	Bad          []FileMismatch `json:"bad,omitempty"`
	Extra        []string       `json:"extra,omitempty"`
	DurationMS   int64          `json:"durationMS"`
}

// VerifyPackage 对整个包做分目录校验，返回每个目录的独立结果（顺序与 m.Dirs 一致）。
// 这是「页面资源分目录校验，坏一个不影响其他」的核心：调用方按 DirResult.OK
// 决定每个目录的可用性，而不是得到一个非黑即白的包级结论。
func VerifyPackage(pkgDir string, m *Manifest) []DirResult {
	entriesByDir := map[string][]FileEntry{}
	for _, e := range m.Files {
		entriesByDir[e.Dir] = append(entriesByDir[e.Dir], e)
	}
	results := make([]DirResult, 0, len(m.Dirs))
	for _, dr := range m.Dirs {
		results = append(results, VerifyDir(pkgDir, dr, entriesByDir[dr.Path]))
	}
	return results
}

// AllDirsOK 报告所有目录是否通过（升级提交前的全量门禁使用）。
func AllDirsOK(rs []DirResult) bool {
	for _, r := range rs {
		if !r.OK {
			return false
		}
	}
	return len(rs) > 0
}

// FailedDirs 返回未通过的目录名。
func FailedDirs(rs []DirResult) []string {
	var out []string
	for _, r := range rs {
		if !r.OK {
			out = append(out, r.Dir)
		}
	}
	return out
}

// VerifyDir 校验单个目录根及其全部条目。
// 先比尺寸再比 SHA-256；同时重算实际目录根与清单根比对，并列出多余文件。
func VerifyDir(pkgDir string, dr DirRoot, entries []FileEntry) DirResult {
	start := time.Now()
	res := DirResult{Dir: dr.Path, ExpectedRoot: dr.Root, Files: len(entries)}
	expectedPaths := map[string]bool{}
	actualEntries := make([]FileEntry, 0, len(entries))

	for _, e := range entries {
		expectedPaths[e.Path] = true
		full := filepath.Join(pkgDir, filepath.FromSlash(e.Path))
		st, err := os.Stat(full)
		if err != nil {
			res.Missing = append(res.Missing, e.Path)
			res.Bad = append(res.Bad, FileMismatch{Path: e.Path, Reason: "missing"})
			continue
		}
		if !st.Mode().IsRegular() {
			res.Bad = append(res.Bad, FileMismatch{Path: e.Path, Reason: "not-regular"})
			continue
		}
		if st.Size() != e.Size {
			res.Bad = append(res.Bad, FileMismatch{
				Path: e.Path, Reason: "size", Expected: e.SHA256,
			})
			// 尺寸不符仍尝试读哈希用于诊断，但根已不可能一致。
		}
		f, err := os.Open(full)
		if err != nil {
			res.Missing = append(res.Missing, e.Path)
			res.Bad = append(res.Bad, FileMismatch{Path: e.Path, Reason: "open"})
			continue
		}
		fp, n, herr := HashReader(f)
		_ = f.Close()
		if herr != nil {
			res.Bad = append(res.Bad, FileMismatch{Path: e.Path, Reason: "read"})
			continue
		}
		res.Bytes += n
		actualEntries = append(actualEntries, FileEntry{Path: e.Path, Dir: dr.Path, Size: n, SHA256: fp})
		if fp != e.SHA256 {
			res.Bad = append(res.Bad, FileMismatch{
				Path: e.Path, Reason: "hash", Expected: e.SHA256, Actual: fp,
			})
		}
	}

	// 重算实际目录根（按实际哈希），与清单根独立比对一次。
	if len(actualEntries) > 0 {
		res.ActualRoot = DirRootOf(actualEntries).Root
	}
	if res.ActualRoot == dr.Root && len(res.Bad) == 0 && len(res.Missing) == 0 {
		res.OK = true
	}

	// 列出该目录内的多余直接文件（不致命：可能是运行期缓存；仅上报）。
	// 子目录属于各自的校验单元，不在此重复统计。
	dirFull := filepath.Join(pkgDir, filepath.FromSlash(dr.Path))
	if entries, rerr := os.ReadDir(dirFull); rerr == nil {
		for _, d := range entries {
			if d.IsDir() || d.Type()&os.ModeType != 0 {
				continue
			}
			rel := d.Name()
			if dr.Path != "." && dr.Path != "" {
				rel = dr.Path + "/" + d.Name()
			}
			if !expectedPaths[rel] {
				res.Extra = append(res.Extra, rel)
			}
		}
	}
	sort.Strings(res.Extra)
	res.DurationMS = time.Since(start).Milliseconds()
	return res
}

// DirResolver 是离线首启/运行期的分目录解析器：
// 优先从当前包取资源；某个目录校验失败（坏块/截断/位腐）时，
// 仅把该目录回退到上一好版本包，其余目录继续由当前包提供——
// 一个目录坏了不影响其他页面与资源。
type DirResolver struct {
	primary   string
	current   *Manifest
	secondary string
	previous  *Manifest

	mu      sync.Mutex
	results map[string]DirResult
}

// NewDirResolver 创建解析器。secondary/previous 可空（无旧版本可回退）。
func NewDirResolver(primary string, current *Manifest, secondary string, previous *Manifest) *DirResolver {
	return &DirResolver{
		primary:   primary,
		current:   current,
		secondary: secondary,
		previous:  previous,
		results:   map[string]DirResult{},
	}
}

// Check 校验并缓存某个目录的结果。
func (r *DirResolver) Check(dir string) DirResult {
	r.mu.Lock()
	if res, ok := r.results[dir]; ok {
		r.mu.Unlock()
		return res
	}
	r.mu.Unlock()

	var dr DirRoot
	var entries []FileEntry
	for _, d := range r.current.Dirs {
		if d.Path == dir {
			dr = d
			break
		}
	}
	for _, e := range r.current.Files {
		if e.Dir == dir {
			entries = append(entries, e)
		}
	}
	res := VerifyDir(r.primary, dr, entries)

	r.mu.Lock()
	r.results[dir] = res
	r.mu.Unlock()
	return res
}

// Result 返回已缓存的目录校验结果（未校验过则先校验）。
func (r *DirResolver) Result(dir string) DirResult { return r.Check(dir) }

// Resolve 返回资源文件的本地路径与来源（"primary" 或 "previous"）。
// 若当前包该目录健康，直接返回当前包路径；否则尝试上一好版本；
// 两边都不可用时返回 ErrDirQuarantined（调用方应展示离线兜底页）。
func (r *DirResolver) Resolve(rel string) (path string, source string, err error) {
	rel, perr := SafeRelPath(rel)
	if perr != nil {
		return "", "", perr
	}
	dir := DirOf(rel)
	primaryPath := filepath.Join(r.primary, filepath.FromSlash(rel))

	if _, statErr := os.Stat(primaryPath); statErr == nil {
		if res := r.Check(dir); res.OK {
			return primaryPath, "primary", nil
		}
	}

	// 当前目录损坏或文件缺失：逐目录回退到上一好版本。
	if r.secondary != "" && r.previous != nil {
		prevPath := filepath.Join(r.secondary, filepath.FromSlash(rel))
		if _, statErr := os.Stat(prevPath); statErr == nil {
			if r.prevDirHealthy(dir) {
				return prevPath, "previous", nil
			}
		}
	}
	return "", "", fmt.Errorf("%w: %s（当前包与上一版本均不可用）", ErrDirQuarantined, dir)
}

// prevDirHealthy 校验旧版本中的同一目录。
func (r *DirResolver) prevDirHealthy(dir string) bool {
	var dr DirRoot
	var entries []FileEntry
	for _, d := range r.previous.Dirs {
		if d.Path == dir {
			dr = d
			break
		}
	}
	for _, e := range r.previous.Files {
		if e.Dir == dir {
			entries = append(entries, e)
		}
	}
	return VerifyDir(r.secondary, dr, entries).OK
}
