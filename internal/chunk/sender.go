package chunk

import (
	"context"
	"fmt"
)

// MaxNAKRounds 限制拼不齐时的 NAK 轮数，超过判失败（生产中由桥超时兜底）。
const MaxNAKRounds = 32

// RoundTrace 记录一轮核对的缺片与随后重发的序号。
type RoundTrace struct {
	Round      int   `json:"round"`
	Missing    []int `json:"missing"`
	Retransmit []int `json:"retransmit"`
}

// Stats 是一次分片传输的协议计数，用于核对往返次数与重传代价。
type Stats struct {
	TID              string       `json:"tid"`
	Chunks           int          `json:"chunks"`            // 初始分片数 N
	NegotiationRTT   int          `json:"negotiation_rtt"`   // 协商往返次数
	StatusRTT        int          `json:"status_rtt"`        // status/ack 往返次数（每轮核对一次）
	NAKRounds        int          `json:"nak_rounds"`        // 收到 Nak 的轮数
	FrameCrossings   int          `json:"frame_crossings"`   // data 帧实际投递总数（初发+重发）
	InitialFrames    int          `json:"initial_frames"`    // 初发帧数
	RetransFrames    int          `json:"retrans_frames"`    // 重发帧数（= 各轮缺片数之和）
	ControlRTT       int          `json:"control_rtt"`       // 控制面往返 = NegotiationRTT + StatusRTT
	BridgeCalls      int          `json:"bridge_calls"`      // 按本仓库请求-回包桥模型折算的总桥调用 = FrameCrossings + ControlRTT
	RetransmittedSeq []int        `json:"retransmitted_seq"` // 所有被重发过的序号（去重保序）
	Rounds           []RoundTrace `json:"rounds,omitempty"`
}

// Result 是一次成功传输的结果：统计 + 接收端拼包器（可取有序片/拼接负载）。
type Result struct {
	Stats    Stats
	Receiver *Receiver
	Profile  Profile
}

// Session 是发送端分片会话：把已切好的 chunks（每片原始字节）按协议发出，
// 用 Status 核对拼装结果，收到 Nak 只重发缺失序号。
//
// chunks 可以是 SplitBytes 的字节片，也可以是 BatchEncode 的批 JSON——
// 协议不关心片内结构。
func Run(ctx context.Context, tid string, chunks [][]byte, prof Profile, car Carrier, negRTT int) (*Result, error) {
	if len(chunks) == 0 {
		return nil, fmt.Errorf("%w: 没有分片", ErrFrameBad)
	}
	total := len(chunks)
	st := Stats{
		TID: tid, Chunks: total, InitialFrames: total,
		NegotiationRTT: negRTT,
	}
	retransSet := map[int]bool{}

	// 第一轮：把全部片突发投递给对端。
	pending := make([]int, total)
	for i := range pending {
		pending[i] = i
	}
	if err := sendChunks(car, tid, total, chunks, pending, &st, retransSet, false); err != nil {
		return nil, err
	}

	// 核对-重传循环：每轮一次 Status 往返；Nak 只重发列出的缺片。
	for round := 1; round <= MaxNAKRounds; round++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		status := &Frame{Version: ProtocolVersion, Kind: KindStatus, TID: tid}
		resp, err := car.Exchange(ctx, status)
		st.StatusRTT++
		if err != nil {
			return nil, fmt.Errorf("chunk: 状态核对失败: %w", err)
		}
		if resp == nil {
			return nil, fmt.Errorf("chunk: 状态核对空应答")
		}
		switch resp.Kind {
		case KindAck:
			st.ControlRTT = st.NegotiationRTT + st.StatusRTT
			st.BridgeCalls = st.FrameCrossings + st.ControlRTT
			r := carReceiver(car, tid)
			return &Result{Stats: st, Receiver: r, Profile: prof}, nil
		case KindNak:
			missing := dedupSorted(resp.Missing)
			if len(missing) == 0 {
				// 对端说缺但没列序号：视为协议异常，继续核对会空转，直接报错。
				return nil, fmt.Errorf("%w: Nak 未带缺失序号", ErrFrameBad)
			}
			st.NAKRounds++
			rt := RoundTrace{Round: round, Missing: append([]int(nil), missing...)}
			if err := sendChunks(car, tid, total, chunks, missing, &st, retransSet, true); err != nil {
				return nil, err
			}
			rt.Retransmit = append([]int(nil), missing...)
			st.Rounds = append(st.Rounds, rt)
		default:
			return nil, fmt.Errorf("%w: 状态应答 kind=%s", ErrFrameBad, resp.Kind)
		}
	}
	return nil, fmt.Errorf("%w: tid=%s", ErrRetransmitExhausted, tid)
}

// sendChunks 投递指定序号的片。isRetrans 决定是否计入重传统计。
func sendChunks(car Carrier, tid string, total int, chunks [][]byte, seqs []int, st *Stats, retransSet map[int]bool, isRetrans bool) error {
	for _, seq := range seqs {
		if seq < 0 || seq >= len(chunks) {
			return fmt.Errorf("%w: 重发序号 %d 越界（total=%d）", ErrFrameBad, seq, total)
		}
		f := NewDataFrame(tid, seq, total, chunks[seq])
		if err := car.Deliver(f); err != nil {
			return fmt.Errorf("chunk: 投递 seq=%d 失败: %w", seq, err)
		}
		st.FrameCrossings++
		if isRetrans {
			st.RetransFrames++
			if !retransSet[seq] {
				retransSet[seq] = true
				st.RetransmittedSeq = append(st.RetransmittedSeq, seq)
			}
		}
	}
	return nil
}

func dedupSorted(xs []int) []int {
	if len(xs) == 0 {
		return nil
	}
	out := xs[:0]
	prev := -1
	for _, x := range xs {
		if x == prev {
			continue
		}
		out = append(out, x)
		prev = x
	}
	return out
}

// carReceiver 从 Loopback 取接收拼包器；非 Loopback 承载层返回 nil
// （生产承载层应自行在应答/回调里持有 Receiver）。
func carReceiver(car Carrier, tid string) *Receiver {
	if lb, ok := car.(*Loopback); ok {
		return lb.Receiver(tid)
	}
	return nil
}

// Transfer 是“协商 + 分片 + 传输”的一站式入口：先协商 profile，再跑会话。
// want 为调用方期望单片字节；car 为承载层。
func Transfer(ctx context.Context, car Carrier, payloadOrBatches [][]byte, want int) (*Result, Profile, error) {
	n := NewNegotiator()
	prof, negRTT, err := n.Negotiate(ctx, car, want)
	if err != nil {
		return nil, Profile{}, err
	}
	tid := NewTID()
	res, err := Run(ctx, tid, payloadOrBatches, prof, car, negRTT)
	if err != nil {
		return nil, prof, err
	}
	return res, prof, nil
}
