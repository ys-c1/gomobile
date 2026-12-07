package offline

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"io"
	"time"
)

// BlobRef 是一个内容块的拉取引用（指纹 + 声明长度）。
type BlobRef struct {
	SHA256 Fingerprint
	Size   int64
}

// BlobFetcher 按内容指纹拉取一个资源块。
// 生产实现可以是 HTTP 客户端（GET <blobBase>/<sha256>）或 gomobile 桥接；
// 测试/基准用本地目录或内存实现。实现返回的流必须由调用方关闭。
type BlobFetcher interface {
	Fetch(ctx context.Context, ref BlobRef) (io.ReadCloser, error)
}

// BlobFetchStat 记录单个块的拉取结果。
type BlobFetchStat struct {
	SHA256    Fingerprint `json:"sha256"`
	Path      string      `json:"path"`
	Size      int64       `json:"size"`
	FromCache bool        `json:"fromCache"` // CAS 已有，未发起网络请求
}

// UpdateReport 是一次增量升级的完整结果与核对证据。
type UpdateReport struct {
	FromVersion string `json:"fromVersion,omitempty"`
	ToVersion   string `json:"toVersion"`
	FromSeq     int    `json:"fromSeq,omitempty"`
	ToSeq       int    `json:"toSeq"`
	// Plan 是本机按「当前清单 vs 目标签名清单」算出的跨版本对账计划。
	Plan *DeltaManifest `json:"-"`
	// SignedDelta 是服务端下发并通过验签/绑定/一致性核对的增量清单（可能为空）。
	SignedDelta  *DeltaManifest  `json:"-"`
	Fetched      []BlobFetchStat `json:"fetched"`
	FetchedBlobs int             `json:"fetchedBlobs"`
	FetchedBytes int64           `json:"fetchedBytes"`
	ReusedBlobs  int             `json:"reusedBlobs"`
	DirResults   []DirResult     `json:"dirResults"`
	Committed    bool            `json:"committed"`
	ElapsedMS    int64           `json:"elapsedMS"`
}

// Updater 编排「验清单 → 指纹对账 → 增量下载 → 逐块校验 → 分目录校验 → 原子切换」。
// 它是离线包增量下发的客户端主入口，可直接被 gomobile 层或 HTTP 服务调用。
type Updater struct {
	Store *Store
	// Pub 是钉扎的发布方 Ed25519 公钥；清单/增量清单离线验签只用它。
	Pub   ed25519.PublicKey
	Fetch BlobFetcher
	Now   func() time.Time
}

// Update 执行一次增量升级。
//
// targetSigned 是目标版本完整清单的原始字节（含签名），必须先用钉扎公钥验签；
// deltaSigned 可选：服务端增量清单字节。提供时会验签、校验与目标清单的绑定关系，
// 并与本机指纹对账结果做一致性核对（不一致即失败，防错包/攻击）。
//
// 无论是否提供 deltaSigned，实际下载集合都由本机当前清单与目标清单的指纹差决定，
// 因此客户端从任意旧版本跳级（如 v1 直接跳 v3）都只拉取一次最小集合。
//
// 失败语义：下载不完整、哈希不符、验签失败、任一目录校验失败，都不会调用
// Store.Commit——state.json 保持指向旧包，旧版本继续可用。
func (u *Updater) Update(ctx context.Context, targetSigned, deltaSigned []byte) (*UpdateReport, error) {
	now := u.Now
	if now == nil {
		now = time.Now
	}
	start := now()
	rep := &UpdateReport{}

	// 1) 解析并离线验签目标完整清单。
	target, err := ParseManifest(targetSigned)
	if err != nil {
		return rep, err
	}
	if err := target.Verify(u.Pub); err != nil {
		return rep, err
	}
	rep.ToVersion = target.Version
	rep.ToSeq = target.Seq

	// 2) 读取本机当前清单（可能是首次安装）。
	st, err := u.Store.State()
	if err != nil {
		return rep, err
	}
	var current *Manifest
	if st.Current != nil {
		rep.FromVersion = st.Current.Version
		rep.FromSeq = st.Current.Seq
		current, err = LoadManifest(st.Current.PkgDir)
		if err != nil {
			return rep, fmt.Errorf("读取当前离线包清单失败: %w", err)
		}
	}
	// 已是目标版本（同序号且清单摘要一致）：幂等空操作，不下载、不重复提交。
	if st.Current != nil && st.Current.Seq == target.Seq && st.Current.Digest == target.Digest() {
		rep.Committed = true
		rep.ElapsedMS = time.Since(start).Milliseconds()
		return rep, nil
	}

	// 3) 指纹对账：跨版本合并的唯一事实来源。
	plan := BuildDelta(current, target)
	rep.Plan = plan

	// 4) 可选的服务端增量清单：验签 + 绑定目标 + 与本地对账一致。
	if len(deltaSigned) > 0 {
		dm, derr := ParseDelta(deltaSigned)
		if derr != nil {
			return rep, derr
		}
		if verr := dm.Verify(u.Pub); verr != nil {
			return rep, verr
		}
		if dm.PackageID != target.PackageID || dm.TargetVersion != target.Version ||
			dm.TargetSeq != target.Seq || dm.TargetDigest != target.Digest() {
			return rep, fmt.Errorf("%w: delta=%s/%d digest=%s target=%s/%d digest=%s",
				ErrDeltaBinding, dm.TargetVersion, dm.TargetSeq, dm.TargetDigest,
				target.Version, target.Seq, target.Digest())
		}
		// 若服务端增量的 base 与本机当前版本不同（例如跳级用了累计增量），
		// 只要它的最终变更集与本地对账一致即可；不一致则 fail closed。
		if !ChangesEqual(dm.Changes, plan.Changes) {
			return rep, fmt.Errorf("%w: 服务端增量 %s→%s 与本机 %s→%s 对账结果不同",
				ErrDeltaMismatch, dm.BaseVersion, dm.TargetVersion,
				rep.FromVersion, target.Version)
		}
		rep.SignedDelta = dm
	}

	// 5) 暂存目录 + 按去重指纹块下载（CAS 命中则跳过）。
	stage, cleanup, err := u.Store.BeginStaging()
	if err != nil {
		return rep, err
	}
	defer cleanup()

	blobs := plan.RequiredBlobs()
	pathBySHA := map[Fingerprint]string{}
	for _, c := range plan.Changes {
		if c.Entry != nil {
			pathBySHA[c.Entry.SHA256] = c.Path
		}
	}
	for _, e := range blobs {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		stat := BlobFetchStat{SHA256: e.SHA256, Path: pathBySHA[e.SHA256], Size: e.Size}
		if u.Store.HasBlob(e.SHA256) {
			stat.FromCache = true
			rep.ReusedBlobs++
			rep.Fetched = append(rep.Fetched, stat)
			continue
		}
		if u.Fetch == nil {
			return rep, fmt.Errorf("未配置 BlobFetcher，且 CAS 缺少块 %s", e.SHA256)
		}
		rc, ferr := u.Fetch.Fetch(ctx, BlobRef{SHA256: e.SHA256, Size: e.Size})
		if ferr != nil {
			return rep, fmt.Errorf("拉取块 %s: %w", e.SHA256, ferr)
		}
		n, perr := u.Store.PutBlob(rc, e.SHA256, e.Size)
		_ = rc.Close()
		if perr != nil {
			// 不完整/哈希不符：PutBlob 已丢弃临时块；暂存目录随 defer 清理；
			// state.json 从未触碰，旧包继续服务。
			return rep, perr
		}
		stat.Size = n
		rep.FetchedBlobs++
		rep.FetchedBytes += n
		rep.Fetched = append(rep.Fetched, stat)
	}

	// 6) 物化目标版本整树（硬链接 CAS），写入签名清单。
	if err := u.Store.MaterializeTree(stage, target); err != nil {
		return rep, err
	}
	if err := WriteManifest(stage, target); err != nil {
		return rep, err
	}

	// 7) 分目录校验：任一目录不过即拒绝提交。
	results := VerifyPackage(stage, target)
	rep.DirResults = results
	if !AllDirsOK(results) {
		rep.ElapsedMS = time.Since(start).Milliseconds()
		return rep, &VerifyError{Results: results}
	}

	// 8) 原子提交：rename 包目录 + 原子替换 state 指针。
	ptr, err := u.Store.Commit(target, stage)
	if err != nil {
		return rep, err
	}
	_ = ptr
	rep.Committed = true
	rep.ElapsedMS = time.Since(start).Milliseconds()
	return rep, nil
}
