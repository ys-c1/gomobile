package offline

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
)

// 增量清单相关错误。
var (
	// ErrDeltaSignature 增量清单签名校验失败。
	ErrDeltaSignature = errors.New("offline: 增量清单签名校验失败")
	// ErrDeltaBinding 增量清单与目标完整清单不绑定（版本/摘要不一致）。
	ErrDeltaBinding = errors.New("offline: 增量清单与目标清单不匹配")
	// ErrDeltaChain 增量链不连续或无法合并。
	ErrDeltaChain = errors.New("offline: 增量链无法合并")
)

const deltaFormatV1 = 1

// ChangeAction 标识一条增量变更。
type ChangeAction string

const (
	// ChangeUpsert 新增或内容变化：Entry 给出目标版本的指纹条目。
	ChangeUpsert ChangeAction = "upsert"
	// ChangeRemove 目标版本中已删除。
	ChangeRemove ChangeAction = "remove"
)

// Change 是增量清单中的一条路径变更。
type Change struct {
	Path   string       `json:"path"`
	Action ChangeAction `json:"action"`
	// Entry 仅 upsert 时存在，指向目标清单中的条目（含新指纹与尺寸）。
	Entry *FileEntry `json:"entry,omitempty"`
}

// DeltaManifest 是两个版本之间的增量清单（可由发布方签名，客户端离线验签）。
// 它只描述「变了什么」，真正的资源字节按 Entry.SHA256 从内容寻址存储拉取。
type DeltaManifest struct {
	Format        int    `json:"format"`
	PackageID     string `json:"packageId"`
	BaseVersion   string `json:"baseVersion"`
	BaseSeq       int    `json:"baseSeq"`
	TargetVersion string `json:"targetVersion"`
	TargetSeq     int    `json:"targetSeq"`
	// TargetDigest 绑定目标完整 Manifest.Digest()，防止增量清单被挪用到别的目标版本。
	TargetDigest Fingerprint `json:"targetDigest"`
	// Changes 按 Path 排序。
	Changes []Change `json:"changes"`

	SignerKeyID string `json:"signerKeyId,omitempty"`
	Signature   []byte `json:"signature,omitempty"`
}

func (d *DeltaManifest) bodyBytes() []byte {
	c := *d
	c.Signature = nil
	b, err := json.Marshal(&c)
	if err != nil {
		panic(fmt.Sprintf("offline: 增量清单序列化失败: %v", err))
	}
	return b
}

// Sign 用发布方私钥签名增量清单。
func (d *DeltaManifest) Sign(keyID string, priv ed25519.PrivateKey) error {
	if len(priv) != ed25519.PrivateKeySize {
		return fmt.Errorf("%w: 私钥长度 %d", ErrBadKey, len(priv))
	}
	if d.Format == 0 {
		d.Format = deltaFormatV1
	}
	d.SignerKeyID = keyID
	d.Signature = ed25519.Sign(priv, d.bodyBytes())
	return nil
}

// Verify 用钉扎公钥离线验签增量清单。
func (d *DeltaManifest) Verify(pub ed25519.PublicKey) error {
	if len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: 公钥长度 %d", ErrBadKey, len(pub))
	}
	if len(d.Signature) == 0 {
		return ErrUnsignedManifest
	}
	if !ed25519.Verify(pub, d.bodyBytes(), d.Signature) {
		return fmt.Errorf("%w: %s -> %s", ErrDeltaSignature, d.BaseVersion, d.TargetVersion)
	}
	return nil
}

// ParseDelta 解析增量清单字节并做基本校验（不验签）。
func ParseDelta(b []byte) (*DeltaManifest, error) {
	var d DeltaManifest
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, fmt.Errorf("offline: 增量清单 JSON 解析: %v", err)
	}
	if d.Format != deltaFormatV1 || d.PackageID == "" || d.BaseVersion == "" ||
		d.TargetVersion == "" || d.BaseSeq <= 0 || d.TargetSeq <= d.BaseSeq ||
		!d.TargetDigest.Valid() {
		return nil, fmt.Errorf("%w: 增量清单字段非法", ErrBadManifest)
	}
	for i := range d.Changes {
		c := &d.Changes[i]
		clean, err := SafeRelPath(c.Path)
		if err != nil {
			return nil, err
		}
		c.Path = clean
		switch c.Action {
		case ChangeUpsert:
			if c.Entry == nil || !c.Entry.SHA256.Valid() || c.Entry.Size < 0 {
				return nil, fmt.Errorf("%w: upsert %s 缺有效条目", ErrBadManifest, c.Path)
			}
			c.Entry.Path = clean
			if c.Entry.Dir == "" {
				c.Entry.Dir = DirOf(clean)
			}
		case ChangeRemove:
			c.Entry = nil
		default:
			return nil, fmt.Errorf("%w: 未知 action %q", ErrBadManifest, c.Action)
		}
	}
	sortChanges(d.Changes)
	return &d, nil
}

func sortChanges(cs []Change) {
	sort.Slice(cs, func(i, j int) bool { return cs[i].Path < cs[j].Path })
}

// BuildDelta 以两份完整清单做指纹对账，生成从 base 到 target 的增量清单。
// base 为 nil 表示首次安装：target 全部条目都是 upsert（仍走内容寻址下载与校验）。
//
// 关键性质：对账依据是内容指纹而非版本号或路径 mtime，因此客户端无论停在
// 哪个旧版本，直接对「本机当前清单 vs 目标清单」求差，得到的就是跨版本合并后的
// 最小下载集——跳两个版本与逐版本升级相比，下载集合相同、只下一次。
func BuildDelta(base, target *Manifest) *DeltaManifest {
	d := &DeltaManifest{
		Format:        deltaFormatV1,
		PackageID:     target.PackageID,
		TargetVersion: target.Version,
		TargetSeq:     target.Seq,
		TargetDigest:  target.Digest(),
	}
	if base != nil {
		d.BaseVersion = base.Version
		d.BaseSeq = base.Seq
	} else {
		d.BaseVersion = ""
		d.BaseSeq = 0
	}

	baseByPath := map[string]FileEntry{}
	if base != nil {
		for _, e := range base.Files {
			baseByPath[e.Path] = e
		}
	}
	targetByPath := map[string]FileEntry{}
	for _, e := range target.Files {
		targetByPath[e.Path] = e
	}

	for _, e := range target.Files { // target.Files 已按路径排序
		old, ok := baseByPath[e.Path]
		if !ok || old.SHA256 != e.SHA256 || old.Size != e.Size {
			entry := e // 拷贝
			d.Changes = append(d.Changes, Change{Path: e.Path, Action: ChangeUpsert, Entry: &entry})
		}
	}
	if base != nil {
		for _, e := range base.Files {
			if _, ok := targetByPath[e.Path]; !ok {
				d.Changes = append(d.Changes, Change{Path: e.Path, Action: ChangeRemove})
			}
		}
	}
	sortChanges(d.Changes)
	return d
}

// RequiredBlobs 返回增量实际需要下载的内容块，按指纹去重：
// 多个路径引用同一内容（或合并后只剩最终态）时只取一个块。
// 返回顺序按首次出现的路径排序，便于测试与日志稳定。
func (d *DeltaManifest) RequiredBlobs() []FileEntry {
	seen := map[Fingerprint]bool{}
	var out []FileEntry
	for _, c := range d.Changes {
		if c.Action != ChangeUpsert || c.Entry == nil {
			continue
		}
		if seen[c.Entry.SHA256] {
			continue
		}
		seen[c.Entry.SHA256] = true
		out = append(out, *c.Entry)
	}
	return out
}

// RequiredBytes 返回去重后需要传输的字节总数。
func (d *DeltaManifest) RequiredBytes() int64 {
	var n int64
	for _, e := range d.RequiredBlobs() {
		n += e.Size
	}
	return n
}

// ChangesEqual 判定两份增量的变更集合是否等价（忽略签名与清单元数据）。
// 用于校验「链式合并结果 == 直接跨版本增量」以及服务端增量与本地对账一致。
func ChangesEqual(a, b []Change) bool {
	ca, err := json.Marshal(normalizeChanges(a))
	if err != nil {
		return false
	}
	cb, err := json.Marshal(normalizeChanges(b))
	if err != nil {
		return false
	}
	return string(ca) == string(cb)
}

func normalizeChanges(cs []Change) []Change {
	out := append([]Change(nil), cs...)
	sortChanges(out)
	for i := range out {
		if out[i].Entry != nil {
			e := *out[i].Entry
			out[i].Entry = &e
		}
	}
	return out
}

// MergeDeltas 把按版本顺序排列的多条增量链合并成一条跨版本增量。
//
// 合并按「路径最终态」折叠：同一经过多个版本反复修改的路径，只保留最后一条
// upsert 的目标指纹；中间版本独有的内容块随之从下载集中消失。删除与新增也按
// 时间序归并（先删后增则最终为 upsert，先增后删则最终为 remove）。
//
// 合并结果是客户端侧计划（不带发布方签名）；落地时仍以签名目标完整清单为准
// 逐文件校验，因此合并不会削弱离线校验保证。
func MergeDeltas(chain ...*DeltaManifest) (*DeltaManifest, error) {
	if len(chain) == 0 {
		return nil, fmt.Errorf("%w: 没有可合并的增量", ErrDeltaChain)
	}
	pkg := chain[0].PackageID
	final := map[string]FileEntry{}
	removed := map[string]bool{}

	for i, d := range chain {
		if d == nil {
			return nil, fmt.Errorf("%w: 第 %d 条增量为空", ErrDeltaChain, i+1)
		}
		if d.PackageID != pkg {
			return nil, fmt.Errorf("%w: PackageID 不一致 %q vs %q", ErrDeltaChain, pkg, d.PackageID)
		}
		if i > 0 && d.BaseSeq != chain[i-1].TargetSeq {
			return nil, fmt.Errorf("%w: 第 %d 条 baseSeq=%d 与上一条 targetSeq=%d 不连续",
				ErrDeltaChain, i+1, d.BaseSeq, chain[i-1].TargetSeq)
		}
		for _, c := range d.Changes {
			switch c.Action {
			case ChangeUpsert:
				if c.Entry == nil {
					return nil, fmt.Errorf("%w: %s 缺少条目", ErrDeltaChain, c.Path)
				}
				final[c.Path] = *c.Entry
				delete(removed, c.Path)
			case ChangeRemove:
				delete(final, c.Path)
				removed[c.Path] = true
			default:
				return nil, fmt.Errorf("%w: 未知 action %q", ErrDeltaChain, c.Action)
			}
		}
	}

	merged := &DeltaManifest{
		Format:        deltaFormatV1,
		PackageID:     pkg,
		BaseVersion:   chain[0].BaseVersion,
		BaseSeq:       chain[0].BaseSeq,
		TargetVersion: chain[len(chain)-1].TargetVersion,
		TargetSeq:     chain[len(chain)-1].TargetSeq,
		TargetDigest:  chain[len(chain)-1].TargetDigest,
	}
	for p, e := range final {
		entry := e
		merged.Changes = append(merged.Changes, Change{Path: p, Action: ChangeUpsert, Entry: &entry})
	}
	for p := range removed {
		merged.Changes = append(merged.Changes, Change{Path: p, Action: ChangeRemove})
	}
	sortChanges(merged.Changes)
	return merged, nil
}
