package chunk

import (
	"math"
	"strings"
)

// 分片大小的协议常量。单位均为“单片原始负载字节数”（Data 解码后），
// 不是 base64 膨胀后的线长；线长约束由 WireLimit 另算。
const (
	// DefaultWantBytes 是新原生协商时调用方的期望档，取推荐区间中枢 8KiB。
	DefaultWantBytes = 8 << 10

	// MinChunkBytes 是协议允许的最小单片（再小则帧/调用开销主导）。
	MinChunkBytes = 512

	// MaxChunkBytes 是协商上限的硬顶，防止对端通告一个让主线程卡死的巨片。
	MaxChunkBytes = 256 << 10

	// LegacyFrameBytes 是老原生层只认的固定桥接槽位：整帧 JSON ≤ 4096B。
	// 这是移动端老桥常见的固定缓冲/单消息上限。
	LegacyFrameBytes = 4096

	// LegacyWireSafety 是固定槽位上预留的线长余量，吸收 TID 变长、
	// 字段增减与 JSON 转义差异，不取理论最大值。
	LegacyWireSafety = 96

	// LegacyTIDLen / LegacySeqDigits 是反推固定档原始预算时采用的最坏字段宽度，
	// 保证 tid≤32 字符、序号/总数≤6 位（百万片）时整帧仍不超过 LegacyFrameBytes。
	LegacyTIDLen    = 32
	LegacySeqDigits = 6

	// FrameBudgetMS 是 60Hz 一帧的时间预算。
	FrameBudgetMS = 1000.0 / 60.0

	// BaseFrameWorkMS 是页面每帧除分片序列化外的常规工作（渲染/事件/脚本）保守量。
	BaseFrameWorkMS = 3.0

	// FieldBlockMS 是题面给出的不分片线上观测：两万条数组整包序列化卡主线程约 3s。
	FieldBlockMS = 3000.0

	// FieldJankShare 是题面给出的不分片卡顿帧占比 31%。
	FieldJankShare = 0.31
)

// Profile 是一次传输实际生效的分片档（协商结果或老原生回退）。
type Profile struct {
	// ChunkBytes 单片原始负载上限。
	ChunkBytes int `json:"chunk_bytes"`
	// Legacy 为 true 表示走老原生固定档（尺寸不可协商）。
	Legacy bool `json:"legacy"`
	// WireLimit 整帧 JSON 字节上限；0 表示不限制（新原生）。
	WireLimit int `json:"wire_limit,omitempty"`
	// PeerVersion 对端原生版本。
	PeerVersion string `json:"peer_version,omitempty"`
	// Proto 对端支持的线协议版本。
	Proto int `json:"proto"`
	// Negotiated 表示尺寸经过握手协商；false 表示探测/回退得到。
	Negotiated bool `json:"negotiated"`
}

// PeerInfo 是原生层能力描述（可由能力位探针或握手得到）。
type PeerInfo struct {
	NativeVersion string
	// ChunkProto：0 表示老原生（无分片协议）；>=1 支持本协议。
	ChunkProto int
	// MaxChunkBytes：新原生通告可接受的单片原始上限；0 表示用调用方期望值。
	MaxChunkBytes int
	// FixedFrameBytes：老原生只认的固定整帧槽位；>0 时回退固定档。
	FixedFrameBytes int
}

// legacyWireLen 估算给定原始片长在最坏字段宽度下的整帧 JSON 长度：
// data 字段用等长 base64 占位，其余字段取 tid=32、seq=999999、total=1000000、
// crc=4294967295 的最坏值。
func legacyWireLen(rawN int) int {
	f := &Frame{
		Version: ProtocolVersion, Kind: KindData,
		TID:   strings.Repeat("t", LegacyTIDLen),
		Seq:   int(math.Pow10(LegacySeqDigits)) - 1,
		Total: int(math.Pow10(LegacySeqDigits)),
		Size:  rawN,
		CRC:   math.MaxUint32,
		Data:  strings.Repeat("A", base64Len(rawN)),
	}
	return f.WireSize()
}

// LegacyChunkBytes 是默认老原生 4KiB 固定槽位下的单片原始上限。
func LegacyChunkBytes() int { return LegacyChunkBytesForWire(LegacyFrameBytes) }

// LegacyChunkBytesForWire 由老原生固定整帧槽位反推最大原始片长。
func LegacyChunkBytesForWire(wireLimit int) int {
	if wireLimit <= 0 {
		wireLimit = LegacyFrameBytes
	}
	limit := wireLimit - LegacyWireSafety
	if limit < 1024 {
		limit = wireLimit - 16 // 小槽位至少留 16B
	}
	lo, hi := MinChunkBytes, MaxChunkBytes
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if legacyWireLen(mid) <= limit {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}

// LegacyProfile 构造老原生固定档 profile。
func LegacyProfile() Profile {
	return Profile{
		ChunkBytes:  LegacyChunkBytes(),
		Legacy:      true,
		WireLimit:   LegacyFrameBytes,
		Proto:       0,
		Negotiated:  false,
		PeerVersion: "legacy-fixed",
	}
}

// ProfileForPeer 按能力探针得到的原生信息决定分片档：
// 新原生取 min(期望, 对端上限)；老原生回退固定尺寸（不可协商）。
func ProfileForPeer(info PeerInfo, want int) Profile {
	if info.ChunkProto >= ProtocolVersion {
		chunk := ClampChunk(want)
		if info.MaxChunkBytes > 0 && info.MaxChunkBytes < chunk {
			chunk = info.MaxChunkBytes
		}
		return Profile{ChunkBytes: chunk, Proto: ProtocolVersion,
			PeerVersion: info.NativeVersion, Negotiated: true}
	}
	wire := info.FixedFrameBytes
	if wire <= 0 {
		wire = LegacyFrameBytes
	}
	return Profile{
		ChunkBytes:  LegacyChunkBytesForWire(wire),
		Legacy:      true,
		WireLimit:   wire,
		Proto:       0,
		Negotiated:  false,
		PeerVersion: info.NativeVersion,
	}
}

func base64Len(raw int) int { return 4 * ((raw + 2) / 3) }

// ClampChunk 把期望单片尺寸夹到协议允许范围。
func ClampChunk(want int) int {
	if want <= 0 {
		want = DefaultWantBytes
	}
	if want < MinChunkBytes {
		return MinChunkBytes
	}
	if want > MaxChunkBytes {
		return MaxChunkBytes
	}
	return want
}

// TraceFrames 由题面锚点反推观测窗口帧数：
// 3000ms 长任务在 60Hz 下错过 180 个帧截止点，180/0.31 ≈ 581 帧（≈9.68s）。
// 两版对照与分片扫描共用同一窗口，保证卡顿占比口径一致。
func TraceFrames() int {
	missed := int(math.Ceil(FieldBlockMS / FrameBudgetMS)) // 3000/16.6667 = 180
	return int(math.Round(float64(missed) / FieldJankShare))
}
