package offline

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ResourceClass 是资源在离线包中的角色分类。
type ResourceClass string

const (
	// ClassShell 离线壳/入口（HTML、引导脚本、webmanifest）。
	ClassShell ResourceClass = "shell"
	// ClassPage 页面文档（HTML/HTM）。
	ClassPage ResourceClass = "page"
	// ClassScript 脚本与代码分片（JS/MJS）。
	ClassScript ResourceClass = "script"
	// ClassStyle 样式（CSS）。
	ClassStyle ResourceClass = "style"
	// ClassImage 图片（PNG/JPG/WebP/GIF/SVG/AVIF）。
	ClassImage ResourceClass = "image"
	// ClassFont 字体（WOFF/WOFF2/TTF/OTF）。
	ClassFont ResourceClass = "font"
	// ClassData 离线数据（JSON 等）。
	ClassData ResourceClass = "data"
	// ClassMedia 音视频（MP4/WebM/MP3/AAC）。
	ClassMedia ResourceClass = "media"
	// ClassControl 控制面文件：清单、签名、版本指针等，单独直发、不计入资源增量字节。
	ClassControl ResourceClass = "control"
	// ClassOther 未识别类型；字节仍可按指纹增量，但需要在圈定时人工确认。
	ClassOther ResourceClass = "other"
)

// Policy 定义「必须增量下发的资源集合」的圈定规则。
// 内容指纹增量对任意字节都成立，因此默认策略是：除控制面文件外，
// 包内全部资源都属于指纹增量集合；分类只用于统计、目录校验与发布策略。
type Policy struct {
	// ExtClass 扩展名（小写、含点）到资源类别的映射。
	ExtClass map[string]ResourceClass
	// ControlNames 按 basename 精确匹配的控制面文件名。
	ControlNames map[string]bool
	// ControlPrefixes 按路径前缀匹配的控制面路径。
	ControlPrefixes []string
}

// DefaultPolicy 返回离线页面包的默认圈定策略。
func DefaultPolicy() Policy {
	return Policy{
		ExtClass: map[string]ResourceClass{
			".html": ClassPage, ".htm": ClassPage, ".webmanifest": ClassShell,
			".js": ClassScript, ".mjs": ClassScript, ".cjs": ClassScript, ".map": ClassScript,
			".css": ClassStyle,
			".png": ClassImage, ".jpg": ClassImage, ".jpeg": ClassImage,
			".webp": ClassImage, ".gif": ClassImage, ".svg": ClassImage, ".avif": ClassImage, ".ico": ClassImage,
			".woff": ClassFont, ".woff2": ClassFont, ".ttf": ClassFont, ".otf": ClassFont,
			".json": ClassData,
			".mp4":  ClassMedia, ".webm": ClassMedia, ".mov": ClassMedia,
			".mp3": ClassMedia, ".aac": ClassMedia, ".m4a": ClassMedia,
		},
		ControlNames: map[string]bool{
			"manifest.json": true, "manifest.sig": true,
			"delta.json": true, "delta.sig": true,
			"current.json": true, "state.json": true,
			"version.json": true, "build-meta.json": true,
		},
		ControlPrefixes: []string{"meta/", "control/", "signatures/"},
	}
}

// Classify 返回路径的资源类别，以及它是否属于指纹增量集合。
// 控制面文件不参与资源差量（它们是差量的依据与信任根，永远随清单单独下发）。
func (p Policy) Classify(rel string) (ResourceClass, bool) {
	rel = filepath.ToSlash(rel)
	base := filepath.Base(rel)
	if p.ControlNames[base] {
		return ClassControl, false
	}
	for _, pre := range p.ControlPrefixes {
		if strings.HasPrefix(rel, pre) {
			return ClassControl, false
		}
	}
	ext := strings.ToLower(filepath.Ext(base))
	if c, ok := p.ExtClass[ext]; ok {
		// shell/ 目录下的入口资源归类为壳，便于首启关键路径统计。
		if strings.HasPrefix(rel, "shell/") && (c == ClassPage || c == ClassScript) {
			return ClassShell, true
		}
		return c, true
	}
	return ClassOther, true
}

// ClassStats 是一个类别/目录的字节与文件数统计。
type ClassStats struct {
	Class string `json:"class"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
}

// ScopeEntry 是圈定结果中的单个资源。
type ScopeEntry struct {
	Path          string        `json:"path"`
	Dir           string        `json:"dir"`
	Class         ResourceClass `json:"class"`
	Size          int64         `json:"size"`
	SHA256        Fingerprint   `json:"sha256"`
	DeltaEligible bool          `json:"deltaEligible"`
	// Reason 说明归类依据（扩展名/控制面规则）。
	Reason string `json:"reason"`
}

// ScopeReport 是「必须增量下发的资源集合」的圈定报告。
type ScopeReport struct {
	Root string `json:"root"`
	// TotalFiles/TotalBytes 扫描到的全部普通文件（含控制面）。
	TotalFiles int   `json:"totalFiles"`
	TotalBytes int64 `json:"totalBytes"`
	// MustDelta 是必须按内容指纹增量下发的资源集合（DeltaEligible=true）。
	MustDelta []ScopeEntry `json:"mustDelta"`
	// Control 是控制面文件（清单/签名/版本元数据），随清单通道直发。
	Control []ScopeEntry `json:"control"`
	// ByClass 按资源类别汇总（仅 MustDelta）。
	ByClass []ClassStats `json:"byClass"`
	// ByDir 按分目录校验单元汇总（仅 MustDelta）。
	ByDir []ClassStats `json:"byDir"`
	// Warnings 圈定中的风险项，如未识别类型（需要人工确认可指纹化）。
	Warnings []string `json:"warnings"`
}

// MustDeltaBytes 返回必须增量集合的总字节。
func (r *ScopeReport) MustDeltaBytes() int64 {
	var n int64
	for _, e := range r.MustDelta {
		n += e.Size
	}
	return n
}

// ScanScope 扫描资源树并圈定必须增量下发的资源集合。
// 它与 BuildManifestFromTree 使用同一套指纹，圈定结果可直接作为清单条目来源。
func ScanScope(root string, p Policy) (*ScopeReport, error) {
	m, err := BuildManifestFromTree(root, "scope", "0", 1, time.Now())
	if err != nil {
		return nil, err
	}
	rep := &ScopeReport{Root: filepath.Clean(root)}
	rep.MustDelta = []ScopeEntry{}
	rep.Control = []ScopeEntry{}
	classAgg := map[string]*ClassStats{}
	dirAgg := map[string]*ClassStats{}
	for _, e := range m.Files {
		cls, eligible := p.Classify(e.Path)
		reason := "ext:" + strings.ToLower(filepath.Ext(e.Path))
		if cls == ClassControl {
			reason = "control-rule"
		} else if cls == ClassOther {
			reason = "unknown-ext"
			rep.Warnings = append(rep.Warnings,
				fmt.Sprintf("未识别类型 %s（%d 字节）：默认仍按指纹增量，发布前请确认构建产物可复现", e.Path, e.Size))
		}
		se := ScopeEntry{
			Path: e.Path, Dir: e.Dir, Class: cls, Size: e.Size,
			SHA256: e.SHA256, DeltaEligible: eligible, Reason: reason,
		}
		rep.TotalFiles++
		rep.TotalBytes += e.Size
		if eligible {
			rep.MustDelta = append(rep.MustDelta, se)
			ca := classAgg[string(cls)]
			if ca == nil {
				ca = &ClassStats{Class: string(cls)}
				classAgg[string(cls)] = ca
			}
			ca.Files++
			ca.Bytes += e.Size
			da := dirAgg[e.Dir]
			if da == nil {
				da = &ClassStats{Class: e.Dir}
				dirAgg[e.Dir] = da
			}
			da.Files++
			da.Bytes += e.Size
		} else {
			rep.Control = append(rep.Control, se)
		}
	}
	rep.ByClass = sortedStats(classAgg)
	rep.ByDir = sortedStats(dirAgg)
	return rep, nil
}

func sortedStats(m map[string]*ClassStats) []ClassStats {
	out := make([]ClassStats, 0, len(m))
	for _, s := range m {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Bytes != out[j].Bytes {
			return out[i].Bytes > out[j].Bytes
		}
		return out[i].Class < out[j].Class
	})
	return out
}

// WriteScopeToDir 是 ScanScope 的便捷封装：扫描一个已发布版本目录。
// （保留给工具/测试使用；报告序列化由调用方完成。）
func ScopeOfTree(root string) (*ScopeReport, error) {
	if _, err := os.Stat(root); err != nil {
		return nil, err
	}
	return ScanScope(root, DefaultPolicy())
}
