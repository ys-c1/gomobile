package chunk

import (
	"context"
	"errors"
)

// Negotiator 负责分片大小协商与老原生回退。
//
// 两种探测方式：
//   - 在线握手 Negotiate：发 hello，新原生回 hello_ack 并给出双方 min 尺寸；
//     老原生不认识 hello（桥返回未实现/超时），回退固定档。
//   - 能力探针 ProfileForPeer：调用方已有原生能力位/版本（见 internal/caps
//     那套协商），直接用 PeerInfo 定档，连 hello 都不发，避免对老原生发未知方法。
type Negotiator struct{}

// NewNegotiator 建协商器（无状态；缓存由调用方按原生版本维护）。
func NewNegotiator() *Negotiator { return &Negotiator{} }

// Negotiate 走一次在线握手确定 profile。返回的 rtt 是本次控制往返次数（成功=1，
// 老原生握手失败也计 1 次失败探测）。
func (n *Negotiator) Negotiate(ctx context.Context, car Carrier, want int) (Profile, int, error) {
	hello := &Frame{
		Version: ProtocolVersion, Kind: KindHello,
		TID:       NewTID(), // 协商帧自带 ID，便于桥配对
		WantBytes: ClampChunk(want),
		Proto:     ProtocolVersion,
	}
	ack, err := car.Exchange(ctx, hello)
	if err != nil {
		if errors.Is(err, ErrHandshakeUnsupported) {
			return LegacyProfile(), 1, nil
		}
		return Profile{}, 1, err
	}
	if ack == nil || ack.Kind != KindHelloAck {
		return LegacyProfile(), 1, nil
	}
	chunk := ClampChunk(ack.ChunkBytes)
	return Profile{
		ChunkBytes:  chunk,
		Legacy:      ack.Legacy,
		WireLimit:   ack.WireLimit,
		Proto:       ack.Proto,
		PeerVersion: ack.PeerVersion,
		Negotiated:  true,
	}, 1, nil
}

// NegotiateWithPeer 用能力探针结果定档（零线上握手）。
func (n *Negotiator) NegotiateWithPeer(info PeerInfo, want int) Profile {
	return ProfileForPeer(info, want)
}
