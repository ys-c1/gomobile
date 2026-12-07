package chunk

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// Carrier 是分片帧的承载层，对应桥接通道。
//
//	Deliver  投递一帧 data（单向消息；底层桥可仍是请求-回包，由实现决定）；
//	Exchange 完成一次控制帧往返（hello 协商 / status 核对），计一次桥接往返。
//
// 生产环境可用 bridge.Caller 包一个实现：控制帧走 Device.Call 等回包，
// data 帧走桥消息通道；测试与报告用 Loopback。
type Carrier interface {
	Deliver(f *Frame) error
	Exchange(ctx context.Context, req *Frame) (*Frame, error)
}

// Action 是故障注入对一次 data 投递的处置。
type Action int

const (
	ActionOK      Action = iota // 正常投递
	ActionDrop                  // 丢帧：对端收不到
	ActionCorrupt               // 损坏：CRC 失败，对端视为缺片
)

// FaultFunc 决定某 TID 某 Seq 第几次投递的处置。pass 从 1 开始。
type FaultFunc func(tid string, seq, pass int) Action

// DropOnce 构造一个“指定序号在首次投递时丢弃一次”的故障器；
// 重传（pass>=2）一律放行，用于验证只重发缺片。
func DropOnce(seqs ...int) FaultFunc {
	want := make(map[int]bool, len(seqs))
	for _, s := range seqs {
		want[s] = true
	}
	return func(_ string, seq, pass int) Action {
		if pass == 1 && want[seq] {
			return ActionDrop
		}
		return ActionOK
	}
}

// CorruptOnce 同 DropOnce，但首次投递增坏（CRC 失败）。
func CorruptOnce(seqs ...int) FaultFunc {
	want := make(map[int]bool, len(seqs))
	for _, s := range seqs {
		want[s] = true
	}
	return func(_ string, seq, pass int) Action {
		if pass == 1 && want[seq] {
			return ActionCorrupt
		}
		return ActionOK
	}
}

var tidSeq int64

// NewTID 生成一次传输的唯一 ID。
func NewTID() string {
	n := atomic.AddInt64(&tidSeq, 1)
	return fmt.Sprintf("t-%d-%d", time.Now().UnixNano(), n)
}

// Loopback 是进程内桥接模拟：一端是发送方经 Carrier 接口发帧，
// 另一端是原生侧 Receiver 拼包。它逐帧走 Encode→Decode 以覆盖线协议，
// 并可注入丢片/坏片、统计穿越与往返次数。
type Loopback struct {
	Peer  PeerInfo
	Fault FaultFunc

	mu        sync.Mutex
	receivers map[string]*Receiver
	passCount map[string]map[int]int

	deliverCnt  int64
	exchangeCnt int64
}

// NewLoopback 建一个环回链路。peer 描述对端原生能力；nil 视为新原生、不限片长。
func NewLoopback(peer *PeerInfo, fault FaultFunc) *Loopback {
	if peer == nil {
		peer = &PeerInfo{NativeVersion: "gen2-test", ChunkProto: ProtocolVersion}
	}
	return &Loopback{Peer: *peer, Fault: fault, receivers: map[string]*Receiver{}, passCount: map[string]map[int]int{}}
}

// Receiver 取某 TID 的接收拼包器（测试/报告在传输结束后取结果用）。
func (l *Loopback) Receiver(tid string) *Receiver {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.receivers[tid]
}

// Deliver 实现 Carrier。
func (l *Loopback) Deliver(f *Frame) error {
	atomic.AddInt64(&l.deliverCnt, 1)

	l.mu.Lock()
	passes := l.passCount[f.TID]
	if passes == nil {
		passes = map[int]int{}
		l.passCount[f.TID] = passes
	}
	passes[f.Seq]++
	pass := passes[f.Seq]
	fault := ActionOK
	if l.Fault != nil {
		fault = l.Fault(f.TID, f.Seq, pass)
	}
	l.mu.Unlock()

	if fault == ActionDrop {
		return nil // 模拟桥丢帧：发送方不报错，接收端永远等不到
	}

	// 完整走一遍线序列化/反序列化，保证线上格式自洽。
	wire := f.MustEncode()
	if fault == ActionCorrupt {
		b := []byte(wire)
		if len(b) > 20 {
			b[len(b)-20] ^= 0xFF // 翻转 data 区附近一个字节，破坏 base64/CRC
		}
		wire = string(b)
	}
	decoded, raw, err := DecodeFrame(wire)
	if err != nil {
		// CRC/格式错误：接收端不落片，等价于缺片，等待 Nak 重传。
		return nil
	}

	l.mu.Lock()
	r := l.receivers[f.TID]
	if r == nil {
		r = NewReceiver(f.TID, decoded.Total)
		l.receivers[f.TID] = r
	}
	l.mu.Unlock()
	r.Handle(decoded, raw)
	return nil
}

// Exchange 实现 Carrier：处理 hello 协商与 status 核对。
func (l *Loopback) Exchange(_ context.Context, req *Frame) (*Frame, error) {
	atomic.AddInt64(&l.exchangeCnt, 1)
	switch req.Kind {
	case KindHello:
		// 老原生层 ChunkProto=0：不认识分片握手，桥返回“未实现/未知方法”，
		// 协商器据此回退固定档。
		if l.Peer.ChunkProto < ProtocolVersion {
			return nil, ErrHandshakeUnsupported
		}
		want := ClampChunk(req.WantBytes)
		chunk := want
		if l.Peer.MaxChunkBytes > 0 && l.Peer.MaxChunkBytes < chunk {
			chunk = l.Peer.MaxChunkBytes
		}
		if chunk > MaxChunkBytes {
			chunk = MaxChunkBytes
		}
		return &Frame{
			Version: ProtocolVersion, Kind: KindHelloAck, TID: req.TID,
			ChunkBytes: chunk, Proto: ProtocolVersion, PeerVersion: l.Peer.NativeVersion,
		}, nil
	case KindStatus:
		l.mu.Lock()
		r := l.receivers[req.TID]
		l.mu.Unlock()
		if r == nil {
			return NewNAK(req.TID, []int{0}), nil
		}
		if miss := r.Missing(); len(miss) > 0 {
			return NewNAK(req.TID, miss), nil
		}
		return &Frame{Version: ProtocolVersion, Kind: KindAck, TID: req.TID}, nil
	default:
		return nil, fmt.Errorf("%w: 不支持的控制帧 %s", ErrFrameBad, req.Kind)
	}
}

// DeliverCount 返回 data 帧投递次数（含重传）。
func (l *Loopback) DeliverCount() int64 { return atomic.LoadInt64(&l.deliverCnt) }

// ExchangeCount 返回控制帧往返次数。
func (l *Loopback) ExchangeCount() int64 { return atomic.LoadInt64(&l.exchangeCnt) }

// ErrUnsupported 透传哨兵，方便上层 errors.Is。
var ErrUnsupported = errors.New("chunk: 对端不支持")
