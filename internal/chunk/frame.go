// Package chunk 实现大桥接参数的分片传输协议。
//
// 背景：桥接一次传两万条数组时，整包序列化在主线程同步完成，页面卡顿约 3s、
// 卡顿帧占比约 31%。本包给出的协议包含四件事：
//
//   - 数据帧带序号 Seq 与总数 Total，接收端可乱序/去重拼装；
//   - 每片带 CRC32 校验，坏片/缺片由接收端回 Nak（只列缺失序号）；
//   - 发送端只重发 Nak 列出的缺片（选择性重传），不整包重来；
//   - 握手协商单片大小：新原生按双方上限取 min；老原生只认固定 4KiB 槽位，
//     握手被拒/探测到老版本时回退固定档。
//
// 帧本身是一段 JSON 字符串，可直接放进既有 bridge.Msg.Payload 或
// Device.Call 的 payload 字段；不依赖特定桥接实现。
package chunk

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
)

// ProtocolVersion 是分片线协议版本。
const ProtocolVersion = 1

// 帧类型。
const (
	KindHello    = "hello"     // 协商请求：调用方 → 原生
	KindHelloAck = "hello_ack" // 协商应答：原生 → 调用方
	KindData     = "data"      // 数据分片
	KindStatus   = "status"    // 拼装状态核对请求：发送端 → 接收端
	KindNak      = "nak"       // 缺片通知：接收端 → 发送端，Missing 为缺失序号
	KindAck      = "ack"       // 完整接收确认（Status 的成功应答）
)

// 协议级错误。
var (
	// ErrFrameBad 帧 JSON 非法或字段不合法。
	ErrFrameBad = errors.New("chunk: 非法帧")
	// ErrFrameCRC 分片校验和不匹配（传输损坏/被截断）。
	ErrFrameCRC = errors.New("chunk: 分片校验失败")
	// ErrHandshakeUnsupported 对端不认识协商握手（老原生层）。
	ErrHandshakeUnsupported = errors.New("chunk: 对端不支持分片协商（老原生固定档）")
	// ErrRetransmitExhausted 多轮 NAK 后仍拼不齐。
	ErrRetransmitExhausted = errors.New("chunk: 重传多轮后仍缺片")
)

// Frame 是分片协议的线帧。所有跨桥字段都用可直接 JSON 化的基础类型，
// 便于 JS 侧用同一套规则实现。
type Frame struct {
	Version int    `json:"v"`                 // 协议版本，当前 1
	Kind    string `json:"kind"`              // 见 Kind* 常量
	TID     string `json:"tid"`               // 一次传输（一个大包）的唯一 ID
	Seq     int    `json:"seq"`               // 分片序号，从 0 开始
	Total   int    `json:"total"`             // 分片总数
	Size    int    `json:"size"`              // 本片原始负载字节数（Data 解码后）
	CRC     uint32 `json:"crc"`               // 原始负载的 CRC32-IEEE
	Data    string `json:"data,omitempty"`    // 原始分片字节的 base64（标准编码）
	Missing []int  `json:"missing,omitempty"` // Nak：缺失/坏片序号（升序）

	// 协商字段。
	WantBytes   int    `json:"want_bytes,omitempty"`   // Hello：调用方期望的单片原始上限
	ChunkBytes  int    `json:"chunk_bytes,omitempty"`  // HelloAck：协商后单片上限
	PeerVersion string `json:"peer_version,omitempty"` // 原生版本号
	Legacy      bool   `json:"legacy,omitempty"`       // HelloAck：是否老原生固定档
	WireLimit   int    `json:"wire_limit,omitempty"`   // 老原生整帧槽位上限（字节）
	Proto       int    `json:"proto,omitempty"`        // 对端支持的分片协议版本
	Unsupported bool   `json:"unsupported,omitempty"`  // 老原生对 hello 的应答语义
}

// NewDataFrame 构造一个数据帧并计算校验和。chunk 为该片的原始字节。
func NewDataFrame(tid string, seq, total int, chunk []byte) *Frame {
	return &Frame{
		Version: ProtocolVersion, Kind: KindData, TID: tid,
		Seq: seq, Total: total, Size: len(chunk),
		CRC:  crc32.ChecksumIEEE(chunk),
		Data: base64.StdEncoding.EncodeToString(chunk),
	}
}

// NewNAK 构造缺片通知帧。
func NewNAK(tid string, missing []int) *Frame {
	return &Frame{Version: ProtocolVersion, Kind: KindNak, TID: tid, Missing: append([]int(nil), missing...)}
}

// Encode 把帧序列化为跨桥字符串。
func (f *Frame) Encode() (string, error) {
	b, err := json.Marshal(f)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrFrameBad, err)
	}
	return string(b), nil
}

// MustEncode 便于测试/演示，编码失败直接 panic（仅用于构造确定帧）。
func (f *Frame) MustEncode() string {
	s, err := f.Encode()
	if err != nil {
		panic(err)
	}
	return s
}

// DecodeFrame 解析跨桥字符串并做基础校验。数据帧会立即校验 CRC，
// 坏片返回 ErrFrameCRC（调用方应把它当作缺片处理）。
func DecodeFrame(s string) (*Frame, []byte, error) {
	var f Frame
	if err := json.Unmarshal([]byte(s), &f); err != nil {
		return nil, nil, fmt.Errorf("%w: json: %v", ErrFrameBad, err)
	}
	if f.Version != ProtocolVersion {
		return nil, nil, fmt.Errorf("%w: 协议版本=%d", ErrFrameBad, f.Version)
	}
	switch f.Kind {
	case KindHello, KindHelloAck, KindStatus, KindNak, KindAck:
		return &f, nil, nil
	case KindData:
	default:
		return nil, nil, fmt.Errorf("%w: 未知 kind=%q", ErrFrameBad, f.Kind)
	}
	if f.TID == "" {
		return nil, nil, fmt.Errorf("%w: 缺少 tid", ErrFrameBad)
	}
	if f.Seq < 0 || f.Total <= 0 || f.Seq >= f.Total {
		return nil, nil, fmt.Errorf("%w: seq=%d total=%d 越界", ErrFrameBad, f.Seq, f.Total)
	}
	raw, err := base64.StdEncoding.DecodeString(f.Data)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: base64: %v", ErrFrameBad, err)
	}
	if len(raw) != f.Size {
		return nil, nil, fmt.Errorf("%w: size=%d 实际=%d", ErrFrameBad, f.Size, len(raw))
	}
	if crc32.ChecksumIEEE(raw) != f.CRC {
		return &f, raw, ErrFrameCRC
	}
	return &f, raw, nil
}

// WireSize 返回帧 JSON 序列化后的字节数（用于核对老原生固定槽位）。
func (f *Frame) WireSize() int {
	b, err := json.Marshal(f)
	if err != nil {
		return -1
	}
	return len(b)
}
