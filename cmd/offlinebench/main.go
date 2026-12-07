// Command offlinebench 是离线资源包内容指纹增量下发的证据与核对工具。
//
// 它在工作目录中用确定性内容生成约 200 MiB 的三版本资源树（v1/v2/v3），
// 然后并排跑三条链路：
//
//   - legacy：按版本整包重下（v2 全部文件逐字节限速拉取并落盘、整体替换）；
//   - delta ：指纹清单验签 -> 本机清单与目标清单对账 -> 只拉缺失指纹块 ->
//     逐块哈希校验 -> 分目录校验 -> 原子切换 state 指针；
//   - jump ：客户端停在 v1 直接升级到 v3（跨过 v2），验证只下一次；
//   - merge：把 d12+d23 链式增量折叠合并，与直接 d13 比对。
//
// 输出 artifacts/bench-result.json（全部指标与自检断言）、
// artifacts/volume-breakdown.csv（分目录体积账）、artifacts/scope-report.json
// （必须增量下发资源集合圈定）。任一自检断言失败则退出码非零。
//
//	go run ./cmd/offlinebench [-bandwidth-mbps 200] [-keep]
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"gomobile/internal/offline"
)

type config struct {
	Workdir       string  `json:"workdir"`
	OutJSON       string  `json:"outJson"`
	OutCSV        string  `json:"outCsv"`
	ScopeOut      string  `json:"scopeOut"`
	BandwidthMbps float64 `json:"bandwidthMbps"`
	LaunchRepeats int     `json:"launchRepeats"`
	KeepWorkdir   bool    `json:"keepWorkdir"`
}

type specSummary struct {
	PackageID      string  `json:"packageId"`
	FileCount      int     `json:"fileCount"`
	TotalBytes     int64   `json:"totalBytes"`
	TotalMiB       float64 `json:"totalMiB"`
	V2ChangedPaths int     `json:"v2ChangedPaths"`
	V3ChangedPaths int     `json:"v3ChangedPaths"`
}

type volumeMetrics struct {
	FullV1V2Bytes          int64   `json:"fullV1V2Bytes"`
	FullV1V2Files          int     `json:"fullV1V2Files"`
	DeltaV1V2Bytes         int64   `json:"deltaV1V2Bytes"`
	DeltaV1V2Blobs         int     `json:"deltaV1V2Blobs"`
	RatioFullOverDeltaV2   float64 `json:"ratioFullOverDeltaV2"`
	DeltaV1V3Bytes         int64   `json:"deltaV1V3Bytes"`
	DeltaV1V3Blobs         int     `json:"deltaV1V3Blobs"`
	RatioFullOverDeltaV3   float64 `json:"ratioFullOverDeltaV3"`
	ChainNaiveBytes        int64   `json:"chainNaiveBytes"`
	ChainMergedBytes       int64   `json:"chainMergedBytes"`
	ChainDirectBytes       int64   `json:"chainDirectBytes"`
	ChainMergeEqualsDirect bool    `json:"chainMergeEqualsDirect"`
}

// launchTiming 同时记录全量分目录自检与首启关键目录懒校验两种模式的耗时。
type launchTiming struct {
	VerifyAllMedianMS int64    `json:"verifyAllMedianMS"`
	VerifyAllRunsMS   []int64  `json:"verifyAllRunsMS"`
	CriticalMedianMS  int64    `json:"criticalMedianMS"`
	CriticalRunsMS    []int64  `json:"criticalRunsMS"`
	CriticalDirs      []string `json:"criticalDirs"`
	Ready             bool     `json:"ready"`
}

type legacyTiming struct {
	DownloadWallMS int64        `json:"downloadWallMS"`
	NetworkWaitMS  int64        `json:"networkWaitMS"`
	BytesWritten   int64        `json:"bytesWritten"`
	CommitMS       int64        `json:"commitMS"`
	Launch         launchTiming `json:"launch"`
}

type deltaTiming struct {
	UpdateWallMS   int64        `json:"updateWallMS"`
	ElapsedMS      int64        `json:"elapsedMS"`
	NetworkWaitMS  int64        `json:"networkWaitMS"`
	LocalProcessMS int64        `json:"localProcessMS"`
	FetchedBytes   int64        `json:"fetchedBytes"`
	FetchedBlobs   int          `json:"fetchedBlobs"`
	ReusedBlobs    int          `json:"reusedBlobs"`
	DirsVerified   int          `json:"dirsVerified"`
	FailedDirs     []string     `json:"failedDirs"`
	Launch         launchTiming `json:"launch"`
}

type timingMetrics struct {
	BandwidthBytesPerSec int64        `json:"bandwidthBytesPerSec"`
	LegacyV1V2           legacyTiming `json:"legacyV1V2"`
	DeltaV1V2            deltaTiming  `json:"deltaV1V2"`
	JumpV1V3             deltaTiming  `json:"jumpV1V3"`
}

type groupRow struct {
	Dir            string `json:"dir"`
	FilesV1        int    `json:"filesV1"`
	BytesV1        int64  `json:"bytesV1"`
	ChangedV1V2    int    `json:"changedV1V2"`
	DeltaBytesV1V2 int64  `json:"deltaBytesV1V2"`
	ChangedV1V3    int    `json:"changedV1V3"`
	DeltaBytesV1V3 int64  `json:"deltaBytesV1V3"`
}

type assertion struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// controlPlaneMetrics 记录控制面（签名清单/增量清单）自身的传输体积，
// 它们体量为 KB 级，与 200MB 资源字节分开记账。
type controlPlaneMetrics struct {
	SignedManifestV2Bytes int `json:"signedManifestV2Bytes"`
	SignedDeltaV1V2Bytes  int `json:"signedDeltaV1V2Bytes"`
	SignedDeltaV1V3Bytes  int `json:"signedDeltaV1V3Bytes"`
}

type result struct {
	GeneratedAt  string               `json:"generatedAt"`
	Config       config               `json:"config"`
	Spec         specSummary          `json:"spec"`
	Volume       volumeMetrics        `json:"volume"`
	ControlPlane controlPlaneMetrics  `json:"controlPlane"`
	Timing       timingMetrics        `json:"timing"`
	Groups       []groupRow           `json:"groups"`
	Scope        *offline.ScopeReport `json:"scope"`
	Assertions   []assertion          `json:"assertions"`
	OK           bool                 `json:"ok"`
}

var criticalLaunchDirs = []string{"shell", "pages/home"}

func main() {
	cfg := config{}
	flag.StringVar(&cfg.Workdir, "workdir", "artifacts/offline-bench", "基准工作目录（生成的资源树与客户端状态）")
	flag.StringVar(&cfg.OutJSON, "out", "artifacts/bench-result.json", "结果 JSON 输出路径")
	flag.StringVar(&cfg.OutCSV, "csv", "artifacts/volume-breakdown.csv", "分目录体积账 CSV 输出路径")
	flag.StringVar(&cfg.ScopeOut, "scope-out", "artifacts/scope-report.json", "资源集合圈定报告 JSON 输出路径")
	flag.Float64Var(&cfg.BandwidthMbps, "bandwidth-mbps", 200, "模拟带宽（兆比特/秒），用于限速传输墙钟")
	flag.IntVar(&cfg.LaunchRepeats, "launch-repeats", 3, "首启核对重复次数（取中位数）")
	flag.BoolVar(&cfg.KeepWorkdir, "keep", false, "保留工作目录供检查（默认结束后清理）")
	flag.Parse()

	res, err := runBench(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "bench 失败:", err)
		os.Exit(1)
	}
	if !res.OK {
		fmt.Fprintln(os.Stderr, "bench 自检断言未全部通过，见", cfg.OutJSON)
		os.Exit(1)
	}
	printSummary(res)
}

func runBench(cfg config) (*result, error) {
	ctx := context.Background()
	if !cfg.KeepWorkdir {
		_ = os.RemoveAll(cfg.Workdir)
	}
	if err := os.MkdirAll(cfg.Workdir, 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(cfg.OutJSON), 0o755); err != nil {
		return nil, err
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	bps := int64(cfg.BandwidthMbps * 1_000_000 / 8)

	spec := offline.BenchmarkSpec()
	chgV2 := offline.BenchmarkV2Changes()
	chgV3 := offline.BenchmarkV3Changes()

	server := filepath.Join(cfg.Workdir, "server")
	v1Tree := filepath.Join(server, "pkg-v1")
	v2Tree := filepath.Join(server, "pkg-v2")
	v3Tree := filepath.Join(server, "pkg-v3")
	manDir := filepath.Join(server, "manifests")
	deltaDir := filepath.Join(server, "deltas")
	blobDir := filepath.Join(server, "blobs")
	for _, d := range []string{server, manDir, deltaDir, blobDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}

	fmt.Println("[1/7] 生成约 200MiB 确定性资源树 v1 ...")
	if err := offline.BuildTree(v1Tree, spec, nil); err != nil {
		return nil, err
	}
	fmt.Println("[2/7] 硬链接克隆 v2/v3 并写入版本变更 ...")
	if err := offline.CloneTreeHardlinks(v1Tree, v2Tree); err != nil {
		return nil, err
	}
	if err := offline.RewriteFiles(v2Tree, spec, chgV2); err != nil {
		return nil, err
	}
	if err := offline.CloneTreeHardlinks(v2Tree, v3Tree); err != nil {
		return nil, err
	}
	if err := offline.RewriteFiles(v3Tree, spec, chgV3); err != nil {
		return nil, err
	}

	now := time.Now()
	m1, err := offline.BuildSignedManifest(v1Tree, spec.PackageID, "1.0.0", "bench-key", 1, now, priv)
	if err != nil {
		return nil, err
	}
	m2, err := offline.BuildSignedManifest(v2Tree, spec.PackageID, "1.1.0", "bench-key", 2, now, priv)
	if err != nil {
		return nil, err
	}
	m3, err := offline.BuildSignedManifest(v3Tree, spec.PackageID, "1.2.0", "bench-key", 3, now, priv)
	if err != nil {
		return nil, err
	}
	if err := writeJSON(filepath.Join(manDir, "manifest-v1.json"), m1); err != nil {
		return nil, err
	}
	if err := writeJSON(filepath.Join(manDir, "manifest-v2.json"), m2); err != nil {
		return nil, err
	}
	if err := writeJSON(filepath.Join(manDir, "manifest-v3.json"), m3); err != nil {
		return nil, err
	}

	d12 := offline.BuildDelta(m1, m2)
	d23 := offline.BuildDelta(m2, m3)
	d13 := offline.BuildDelta(m1, m3)
	for _, d := range []*offline.DeltaManifest{d12, d23, d13} {
		if err := d.Sign("bench-key", priv); err != nil {
			return nil, err
		}
	}
	if err := writeJSON(filepath.Join(deltaDir, "delta-v1-v2.json"), d12); err != nil {
		return nil, err
	}
	if err := writeJSON(filepath.Join(deltaDir, "delta-v2-v3.json"), d23); err != nil {
		return nil, err
	}
	if err := writeJSON(filepath.Join(deltaDir, "delta-v1-v3.json"), d13); err != nil {
		return nil, err
	}

	// 发布内容块目录：sha -> 任一包含该内容的版本树文件（硬链接，零额外数据块）。
	fmt.Println("[3/7] 发布内容寻址块、圈定必须增量集合、生成体积账 ...")
	shaSource := map[offline.Fingerprint]string{}
	for _, tv := range []struct {
		m    *offline.Manifest
		tree string
	}{{m1, v1Tree}, {m2, v2Tree}, {m3, v3Tree}} {
		for _, e := range tv.m.Files {
			if _, ok := shaSource[e.SHA256]; !ok {
				shaSource[e.SHA256] = filepath.Join(tv.tree, filepath.FromSlash(e.Path))
			}
		}
	}
	for sha, src := range shaSource {
		dst := filepath.Join(blobDir, string(sha))
		if err := os.Link(src, dst); err != nil {
			if err := copyFileMain(src, dst); err != nil {
				return nil, fmt.Errorf("发布块 %s: %w", sha, err)
			}
		}
	}

	scope, err := offline.ScanScope(v2Tree, offline.DefaultPolicy())
	if err != nil {
		return nil, err
	}
	if err := writeJSON(cfg.ScopeOut, scope); err != nil {
		return nil, err
	}
	groups := buildGroupRows(m1, d12, d13)
	if err := writeCSV(cfg.OutCSV, groups); err != nil {
		return nil, err
	}

	res := &result{GeneratedAt: time.Now().UTC().Format(time.RFC3339), Config: cfg, Groups: groups, Scope: scope}
	res.Spec = specSummary{
		PackageID:      spec.PackageID,
		FileCount:      len(spec.Files),
		TotalBytes:     spec.TotalBytes(),
		TotalMiB:       float64(spec.TotalBytes()) / (1 << 20),
		V2ChangedPaths: len(chgV2),
		V3ChangedPaths: len(chgV3),
	}
	res.Timing.BandwidthBytesPerSec = bps
	res.ControlPlane = controlPlaneMetrics{
		SignedManifestV2Bytes: len(mustJSONMain(m2)),
		SignedDeltaV1V2Bytes:  len(mustJSONMain(d12)),
		SignedDeltaV1V3Bytes:  len(mustJSONMain(d13)),
	}

	// ---- 体积指标 ----
	fullBytesV2 := sumEntries(m2.Files)
	deltaBytesV2 := d12.RequiredBytes()
	deltaBytesV3 := d13.RequiredBytes()
	merged, err := offline.MergeDeltas(d12, d23)
	if err != nil {
		return nil, err
	}
	res.Volume = volumeMetrics{
		FullV1V2Bytes:          fullBytesV2,
		FullV1V2Files:          len(m2.Files),
		DeltaV1V2Bytes:         deltaBytesV2,
		DeltaV1V2Blobs:         len(d12.RequiredBlobs()),
		RatioFullOverDeltaV2:   float64(fullBytesV2) / float64(deltaBytesV2),
		DeltaV1V3Bytes:         deltaBytesV3,
		DeltaV1V3Blobs:         len(d13.RequiredBlobs()),
		RatioFullOverDeltaV3:   float64(fullBytesV2) / float64(deltaBytesV3),
		ChainNaiveBytes:        d12.RequiredBytes() + d23.RequiredBytes(),
		ChainMergedBytes:       merged.RequiredBytes(),
		ChainDirectBytes:       d13.RequiredBytes(),
		ChainMergeEqualsDirect: offline.ChangesEqual(merged.Changes, d13.Changes),
	}

	// ---- 链路 A：legacy 整包重下 ----
	fmt.Println("[4/7] 链路 A：legacy 整包重下（限速", cfg.BandwidthMbps, "Mbps）...")
	legacyRoot := filepath.Join(cfg.Workdir, "client-legacy")
	legacyV1 := filepath.Join(legacyRoot, "pkg-v1")
	legacyStage := filepath.Join(legacyRoot, "stage-v2")
	legacyV2 := filepath.Join(legacyRoot, "pkg-v2")
	if err := offline.CloneTreeHardlinks(v1Tree, legacyV1); err != nil {
		return nil, err
	}
	lt, err := runLegacyFullDownload(ctx, m2, v2Tree, legacyStage, legacyV2, bps)
	if err != nil {
		return nil, err
	}
	lt.Launch = measureBoth(legacyV2, m2, cfg.LaunchRepeats, criticalLaunchDirs)
	res.Timing.LegacyV1V2 = *lt

	// ---- 链路 B：delta v1->v2 ----
	fmt.Println("[5/7] 链路 B：内容指纹增量 v1->v2 ...")
	deltaStore, err := offline.OpenStore(filepath.Join(cfg.Workdir, "client-delta", "store"))
	if err != nil {
		return nil, err
	}
	if _, err := deltaStore.SeedCurrentFromTree(m1, v1Tree); err != nil {
		return nil, err
	}
	thr := offline.NewThrottledFetcher(&offline.DirBlobFetcher{Root: blobDir}, bps, ctx)
	counter := &offline.CountingFetcher{Inner: thr}
	upd := &offline.Updater{Store: deltaStore, Pub: pub, Fetch: counter}
	t0 := time.Now()
	rep, err := upd.Update(ctx, mustJSONMain(m2), mustJSONMain(d12))
	wall := time.Since(t0).Milliseconds()
	if err != nil {
		return nil, fmt.Errorf("delta 升级失败: %w", err)
	}
	cur2, ptr2, err := deltaStore.CurrentManifest()
	if err != nil {
		return nil, err
	}
	res.Timing.DeltaV1V2 = deltaTiming{
		UpdateWallMS:   wall,
		ElapsedMS:      rep.ElapsedMS,
		NetworkWaitMS:  thr.WaitMS(),
		LocalProcessMS: wall - thr.WaitMS(),
		FetchedBytes:   thr.Bytes(),
		FetchedBlobs:   rep.FetchedBlobs,
		ReusedBlobs:    rep.ReusedBlobs,
		DirsVerified:   len(rep.DirResults),
		FailedDirs:     offline.FailedDirs(rep.DirResults),
		Launch:         measureBoth(ptr2.PkgDir, cur2, cfg.LaunchRepeats, criticalLaunchDirs),
	}
	fmt.Printf("       delta: %d 块 / %.2f MiB，墙钟 %dms（限速等待 %dms）；首启全量中位 %dms / 关键路径中位 %dms\n",
		rep.FetchedBlobs, float64(rep.FetchedBytes)/(1<<20), wall, thr.WaitMS(),
		res.Timing.DeltaV1V2.Launch.VerifyAllMedianMS, res.Timing.DeltaV1V2.Launch.CriticalMedianMS)

	// ---- 链路 C：跳级 v1->v3，只下一次 ----
	fmt.Println("[6/7] 链路 C：跨版本跳级 v1->v3（合并后一次下载）...")
	jumpStore, err := offline.OpenStore(filepath.Join(cfg.Workdir, "client-jump", "store"))
	if err != nil {
		return nil, err
	}
	if _, err := jumpStore.SeedCurrentFromTree(m1, v1Tree); err != nil {
		return nil, err
	}
	thrJ := offline.NewThrottledFetcher(&offline.DirBlobFetcher{Root: blobDir}, bps, ctx)
	counterJ := &offline.CountingFetcher{Inner: thrJ}
	updJ := &offline.Updater{Store: jumpStore, Pub: pub, Fetch: counterJ}
	t0 = time.Now()
	repJ, err := updJ.Update(ctx, mustJSONMain(m3), mustJSONMain(d13))
	wallJ := time.Since(t0).Milliseconds()
	if err != nil {
		return nil, fmt.Errorf("跳级升级失败: %w", err)
	}
	cur3, ptr3, err := jumpStore.CurrentManifest()
	if err != nil {
		return nil, err
	}
	res.Timing.JumpV1V3 = deltaTiming{
		UpdateWallMS:   wallJ,
		ElapsedMS:      repJ.ElapsedMS,
		NetworkWaitMS:  thrJ.WaitMS(),
		LocalProcessMS: wallJ - thrJ.WaitMS(),
		FetchedBytes:   thrJ.Bytes(),
		FetchedBlobs:   repJ.FetchedBlobs,
		ReusedBlobs:    repJ.ReusedBlobs,
		DirsVerified:   len(repJ.DirResults),
		FailedDirs:     offline.FailedDirs(repJ.DirResults),
		Launch:         measureBoth(ptr3.PkgDir, cur3, cfg.LaunchRepeats, criticalLaunchDirs),
	}
	fmt.Printf("       jump : 请求 %d 次 / %.2f MiB（对账块 %d）；链合并等价=%v\n",
		counterJ.Calls, float64(thrJ.Bytes())/(1<<20), len(d13.RequiredBlobs()), res.Volume.ChainMergeEqualsDirect)

	// ---- 自检断言 ----
	fmt.Println("[7/7] 核对断言并写出结果 ...")
	res.Assertions = buildAssertions(res, counter.Calls, counterJ.Calls,
		len(d12.RequiredBlobs()), len(d13.RequiredBlobs()), rep, repJ, lt)
	res.OK = true
	for _, a := range res.Assertions {
		if !a.OK {
			res.OK = false
		}
	}
	if err := writeJSON(cfg.OutJSON, res); err != nil {
		return nil, err
	}
	if !cfg.KeepWorkdir {
		_ = os.RemoveAll(cfg.Workdir)
	}
	return res, nil
}

// runLegacyFullDownload 模拟旧版整包升级：按 v2 清单逐文件从发布树拉取，
// 全程限速并真实落盘到 stage，最后 rename 整体替换。
func runLegacyFullDownload(ctx context.Context, m *offline.Manifest, srcTree, stage, finalDir string, bps int64) (*legacyTiming, error) {
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return nil, err
	}
	r := &legacyTiming{}
	t0 := time.Now()
	for _, e := range m.Files {
		src, err := os.Open(filepath.Join(srcTree, filepath.FromSlash(e.Path)))
		if err != nil {
			return nil, err
		}
		tr := offline.NewThrottledReader(src, bps, ctx)
		dst := filepath.Join(stage, filepath.FromSlash(e.Path))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			_ = src.Close()
			return nil, err
		}
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			_ = src.Close()
			return nil, err
		}
		n, cpErr := io.Copy(out, tr)
		_ = out.Close()
		_ = src.Close()
		r.NetworkWaitMS += tr.WaitMS()
		r.BytesWritten += n
		if cpErr != nil {
			return nil, cpErr
		}
	}
	r.DownloadWallMS = time.Since(t0).Milliseconds()

	tc := time.Now()
	if err := os.Rename(stage, finalDir); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(finalDir), "current-version.txt"),
		[]byte(m.Version+"\n"), 0o644); err != nil {
		return nil, err
	}
	r.CommitMS = time.Since(tc).Milliseconds()
	return r, nil
}

// measureBoth 分别跑全量分目录自检与关键目录懒校验，各 repeats 次取中位数。
func measureBoth(pkgDir string, m *offline.Manifest, repeats int, critical []string) launchTiming {
	allRuns, allMedian, lastAll, err := offline.MeasureLaunch(pkgDir, m, nil, repeats)
	if err != nil {
		return launchTiming{Ready: false, CriticalDirs: critical}
	}
	critRuns, critMedian, lastCrit, err := offline.MeasureLaunch(pkgDir, m, critical, repeats)
	if err != nil {
		return launchTiming{
			VerifyAllMedianMS: allMedian, VerifyAllRunsMS: allRuns,
			CriticalDirs: critical, Ready: false,
		}
	}
	return launchTiming{
		VerifyAllMedianMS: allMedian, VerifyAllRunsMS: allRuns,
		CriticalMedianMS: critMedian, CriticalRunsMS: critRuns,
		CriticalDirs: critical,
		Ready:        lastAll.Ready && lastCrit.Ready,
	}
}

func buildGroupRows(m1 *offline.Manifest, d12, d13 *offline.DeltaManifest) []groupRow {
	rows := map[string]*groupRow{}
	ensure := func(dir string) *groupRow {
		r, ok := rows[dir]
		if !ok {
			r = &groupRow{Dir: dir}
			rows[dir] = r
		}
		return r
	}
	for _, e := range m1.Files {
		r := ensure(e.Dir)
		r.FilesV1++
		r.BytesV1 += e.Size
	}
	addDelta := func(d *offline.DeltaManifest, which int) {
		blobBytes := map[string]int64{}
		for _, b := range d.RequiredBlobs() {
			blobBytes[b.Dir] += b.Size
		}
		for _, c := range d.Changes {
			if c.Action != offline.ChangeUpsert || c.Entry == nil {
				continue
			}
			r := ensure(c.Entry.Dir)
			if which == 12 {
				r.ChangedV1V2++
			} else {
				r.ChangedV1V3++
			}
		}
		for dir, n := range blobBytes {
			r := ensure(dir)
			if which == 12 {
				r.DeltaBytesV1V2 += n
			} else {
				r.DeltaBytesV1V3 += n
			}
		}
	}
	addDelta(d12, 12)
	addDelta(d13, 13)
	out := make([]groupRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].BytesV1 > out[j].BytesV1 })
	return out
}

func buildAssertions(res *result, callsV2, callsJump, wantBlobsV2, wantBlobsJump int,
	rep, repJ *offline.UpdateReport, lt *legacyTiming) []assertion {
	v := res.Volume
	var as []assertion
	add := func(name string, ok bool, detail string) {
		as = append(as, assertion{Name: name, OK: ok, Detail: detail})
	}
	add("体积差约 6 倍（整包/增量）", v.RatioFullOverDeltaV2 >= 5.8 && v.RatioFullOverDeltaV2 <= 6.2,
		fmt.Sprintf("full=%d B delta=%d B ratio=%.3f", v.FullV1V2Bytes, v.DeltaV1V2Bytes, v.RatioFullOverDeltaV2))
	add("增量传输量低于整包 1/5", v.DeltaV1V2Bytes*5 < v.FullV1V2Bytes,
		fmt.Sprintf("delta/full=%.3f", float64(v.DeltaV1V2Bytes)/float64(v.FullV1V2Bytes)))
	add("v1->v2 下载块数等于对账块数", callsV2 == wantBlobsV2 && rep.Committed,
		fmt.Sprintf("calls=%d want=%d", callsV2, wantBlobsV2))
	add("跨版本跳级只发起一次块请求", callsJump == wantBlobsJump && repJ.Committed,
		fmt.Sprintf("calls=%d wantBlobs=%d committed=%v", callsJump, wantBlobsJump, repJ.Committed))
	add("链式合并等价于直接跨版本增量", v.ChainMergeEqualsDirect && v.ChainMergedBytes == v.ChainDirectBytes,
		fmt.Sprintf("naive=%d merged=%d direct=%d", v.ChainNaiveBytes, v.ChainMergedBytes, v.ChainDirectBytes))
	add("delta 升级全部分目录校验通过", len(res.Timing.DeltaV1V2.FailedDirs) == 0 && rep.Committed,
		fmt.Sprintf("dirs=%d failed=%v", res.Timing.DeltaV1V2.DirsVerified, res.Timing.DeltaV1V2.FailedDirs))
	add("跳级 v3 全部分目录校验通过", len(res.Timing.JumpV1V3.FailedDirs) == 0 && repJ.Committed,
		fmt.Sprintf("dirs=%d failed=%v", res.Timing.JumpV1V3.DirsVerified, res.Timing.JumpV1V3.FailedDirs))
	add("legacy 整包落盘字节等于清单总量", lt.BytesWritten == v.FullV1V2Bytes,
		fmt.Sprintf("written=%d full=%d", lt.BytesWritten, v.FullV1V2Bytes))
	add("legacy 首启两种模式核对就绪", lt.Launch.Ready,
		fmt.Sprintf("verifyAllMedian=%dms criticalMedian=%dms", lt.Launch.VerifyAllMedianMS, lt.Launch.CriticalMedianMS))
	add("delta 首启两种模式核对就绪", res.Timing.DeltaV1V2.Launch.Ready,
		fmt.Sprintf("verifyAllMedian=%dms criticalMedian=%dms",
			res.Timing.DeltaV1V2.Launch.VerifyAllMedianMS, res.Timing.DeltaV1V2.Launch.CriticalMedianMS))
	add("jump 首启关键路径核对就绪", res.Timing.JumpV1V3.Launch.Ready,
		fmt.Sprintf("criticalMedian=%dms", res.Timing.JumpV1V3.Launch.CriticalMedianMS))
	return as
}

func printSummary(res *result) {
	v := res.Volume
	t := res.Timing
	fmt.Println()
	fmt.Println("================ offlinebench 证据摘要 ================")
	fmt.Printf("资源包: %d 个文件, %.2f MiB（v1）\n", res.Spec.FileCount, res.Spec.TotalMiB)
	fmt.Printf("体积: 整包 v1->v2 = %.2f MiB（%d 文件）\n", float64(v.FullV1V2Bytes)/(1<<20), v.FullV1V2Files)
	fmt.Printf("      增量 v1->v2 = %.2f MiB（%d 块）  比值 %.2fx\n",
		float64(v.DeltaV1V2Bytes)/(1<<20), v.DeltaV1V2Blobs, v.RatioFullOverDeltaV2)
	fmt.Printf("      跳级 v1->v3 = %.2f MiB（%d 块）  比值 %.2fx\n",
		float64(v.DeltaV1V3Bytes)/(1<<20), v.DeltaV1V3Blobs, v.RatioFullOverDeltaV3)
	fmt.Printf("链合并: 朴素拼接 %.2f MiB -> 折叠合并 %.2f MiB（直接 d13 %.2f MiB，等价=%v）\n",
		float64(v.ChainNaiveBytes)/(1<<20), float64(v.ChainMergedBytes)/(1<<20),
		float64(v.ChainDirectBytes)/(1<<20), v.ChainMergeEqualsDirect)
	fmt.Printf("带宽模型: %.1f Mbps（%d B/s）\n", res.Config.BandwidthMbps, t.BandwidthBytesPerSec)
	fmt.Printf("legacy 整包: 下载墙钟 %dms（限速等待 %dms）提交 %dms；首启全量中位 %dms / 关键路径中位 %dms\n",
		t.LegacyV1V2.DownloadWallMS, t.LegacyV1V2.NetworkWaitMS, t.LegacyV1V2.CommitMS,
		t.LegacyV1V2.Launch.VerifyAllMedianMS, t.LegacyV1V2.Launch.CriticalMedianMS)
	fmt.Printf("delta 增量 : 升级墙钟 %dms（限速等待 %dms / 本地处理 %dms）；首启全量中位 %dms / 关键路径中位 %dms\n",
		t.DeltaV1V2.UpdateWallMS, t.DeltaV1V2.NetworkWaitMS, t.DeltaV1V2.LocalProcessMS,
		t.DeltaV1V2.Launch.VerifyAllMedianMS, t.DeltaV1V2.Launch.CriticalMedianMS)
	fmt.Printf("jump 跳级  : 升级墙钟 %dms（限速等待 %dms / 本地处理 %dms）；首启关键路径中位 %dms；块请求 %d 次\n",
		t.JumpV1V3.UpdateWallMS, t.JumpV1V3.NetworkWaitMS, t.JumpV1V3.LocalProcessMS,
		t.JumpV1V3.Launch.CriticalMedianMS, t.JumpV1V3.FetchedBlobs)
	fmt.Println("断言:")
	for _, a := range res.Assertions {
		mark := "PASS"
		if !a.OK {
			mark = "FAIL"
		}
		fmt.Printf("  [%s] %s — %s\n", mark, a.Name, a.Detail)
	}
	fmt.Println("输出:", res.Config.OutJSON, "/", res.Config.OutCSV, "/", res.Config.ScopeOut)
	fmt.Println("======================================================")
}

func sumEntries(es []offline.FileEntry) int64 {
	var n int64
	for _, e := range es {
		n += e.Size
	}
	return n
}

func mustJSONMain(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func writeJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

func writeCSV(path string, rows []groupRow) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	header := []string{"dir", "filesV1", "bytesV1", "changedV1V2", "deltaBytesV1V2", "changedV1V3", "deltaBytesV1V3"}
	if err := w.Write(header); err != nil {
		return err
	}
	for _, r := range rows {
		_ = w.Write([]string{
			r.Dir,
			fmt.Sprintf("%d", r.FilesV1), fmt.Sprintf("%d", r.BytesV1),
			fmt.Sprintf("%d", r.ChangedV1V2), fmt.Sprintf("%d", r.DeltaBytesV1V2),
			fmt.Sprintf("%d", r.ChangedV1V3), fmt.Sprintf("%d", r.DeltaBytesV1V3),
		})
	}
	w.Flush()
	return w.Error()
}

func copyFileMain(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}
