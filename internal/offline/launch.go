package offline

import (
	"sort"
	"time"
)

// LaunchReport 描述一次离线首启的就绪核对结果与耗时。
type LaunchReport struct {
	// Mode: "verify-all"（全量分目录校验）或 "critical"（仅首启关键目录懒校验）。
	Mode string `json:"mode"`
	// Ready 关键目录（或全部目录）是否全部通过。
	Ready bool `json:"ready"`
	// DirResults 本次实际校验的目录结果。
	DirResults    []DirResult `json:"dirResults"`
	VerifiedDirs  int         `json:"verifiedDirs"`
	VerifiedBytes int64       `json:"verifiedBytes"`
	ElapsedMS     int64       `json:"elapsedMS"`
	// EntryPages 包内可作为离线入口的页面目录（含 index.html）。
	EntryPages []string `json:"entryPages"`
	// ShellEntry 离线壳入口文件（shell/index.html 等）。
	ShellEntry string `json:"shellEntry,omitempty"`
}

// FirstLaunch 执行离线首启就绪流程：分目录完整性校验 + 入口页面索引。
//
// criticalDirs 为空时校验全部目录（严格模式，等价于升级后全量自检）；
// 传入关键目录（如 ["shell","pages/home"]）时只校验首启路径上的目录，
// 其余目录在运行期由 DirResolver 按需校验——这正是分目录校验带来的
// 首启关键路径缩短与故障隔离。
func FirstLaunch(pkgDir string, m *Manifest, criticalDirs []string) (*LaunchReport, error) {
	start := time.Now()
	mode := "verify-all"
	want := map[string]bool{}
	if len(criticalDirs) > 0 {
		mode = "critical"
		for _, d := range criticalDirs {
			want[d] = true
		}
	}

	var roots []DirRoot
	for _, dr := range m.Dirs {
		if len(want) == 0 || want[dr.Path] {
			roots = append(roots, dr)
		}
	}
	entriesByDir := map[string][]FileEntry{}
	for _, e := range m.Files {
		if len(want) == 0 || want[e.Dir] {
			entriesByDir[e.Dir] = append(entriesByDir[e.Dir], e)
		}
	}

	res := &LaunchReport{Mode: mode}
	for _, dr := range roots {
		r := VerifyDir(pkgDir, dr, entriesByDir[dr.Path])
		res.DirResults = append(res.DirResults, r)
		res.VerifiedDirs++
		res.VerifiedBytes += r.Bytes
		if !r.OK {
			res.Ready = false
		}
	}
	if len(res.DirResults) > 0 {
		res.Ready = true
		for _, r := range res.DirResults {
			if !r.OK {
				res.Ready = false
				break
			}
		}
	}

	// 建立入口索引：哪些页面目录有 index.html，壳入口在哪。
	hasIndex := map[string]bool{}
	for _, e := range m.Files {
		if e.Path == e.Dir+"/index.html" || e.Path == e.Dir+"/index.htm" {
			hasIndex[e.Dir] = true
			if e.Dir == "shell" && res.ShellEntry == "" {
				res.ShellEntry = e.Path
			}
		}
	}
	for d := range hasIndex {
		res.EntryPages = append(res.EntryPages, d)
	}
	sort.Strings(res.EntryPages)

	res.ElapsedMS = time.Since(start).Milliseconds()
	return res, nil
}

// MeasureLaunch 重复运行首启核对 times 次，返回每次耗时（毫秒）与中位数。
// 基准工具用它抹平调度噪声；返回的 report 取最后一次结果。
func MeasureLaunch(pkgDir string, m *Manifest, criticalDirs []string, times int) (durationsMS []int64, medianMS int64, last *LaunchReport, err error) {
	if times <= 0 {
		times = 1
	}
	for i := 0; i < times; i++ {
		last, err = FirstLaunch(pkgDir, m, criticalDirs)
		if err != nil {
			return nil, 0, nil, err
		}
		durationsMS = append(durationsMS, last.ElapsedMS)
	}
	sorted := append([]int64(nil), durationsMS...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	medianMS = sorted[len(sorted)/2]
	return durationsMS, medianMS, last, nil
}
