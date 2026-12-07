package api

import (
	"context"

	"gomobile/internal/chunk"
)

// ChunkWanted 返回本次分片期望的单片字节：显式传入优先，否则用 Options 默认。
func (d *Device) ChunkWanted(want int) int {
	if want > 0 {
		return want
	}
	if d.Opt.ChunkWantedBytes > 0 {
		return d.Opt.ChunkWantedBytes
	}
	return chunk.DefaultWantBytes
}

// ChunkProfile 走在线握手协商分片档。
//
// car 是帧承载层：生产环境用 bridge.Caller 包一个实现（控制帧走 Device.Call
// 等回包，data 帧走桥消息）；测试/演示用 chunk.NewLoopback。
// 老原生不认识 hello 时，chunk.Negotiator 内部回退固定档，不返回错误。
// 返回的 rtt 是协商往返次数（老原生失败探测也计 1）。
func (d *Device) ChunkProfile(ctx context.Context, car ChunkCarrier, want int) (ChunkProfile, int, error) {
	return d.Chunker.Negotiate(ctx, car, d.ChunkWanted(want))
}

// ChunkProfileForPeer 用已有的原生能力位/版本直接定档（零握手），
// 适合已经接了能力协商层（internal/caps 那套）的宿主。
func (d *Device) ChunkProfileForPeer(peer chunk.PeerInfo, want int) ChunkProfile {
	return d.Chunker.NegotiateWithPeer(peer, d.ChunkWanted(want))
}

// ChunkTransfer 跑一次分片会话：chunks 是已切好的片（chunk.SplitBytes
// 的字节片，或 chunk.BatchEncode 的批 JSON），prof 来自 ChunkProfile。
// 协议内部完成 Status 核对与只补缺片的选择性重传。
func (d *Device) ChunkTransfer(ctx context.Context, tid string, chunks [][]byte, prof ChunkProfile, car ChunkCarrier, negRTT int) (*ChunkResult, error) {
	return chunk.Run(ctx, tid, chunks, prof, car, negRTT)
}

// NewChunkLoopback 建一个进程内环回链路（测试、演示与报告用）。
func NewChunkLoopback(peer *chunk.PeerInfo, fault chunk.FaultFunc) *chunk.Loopback {
	return chunk.NewLoopback(peer, fault)
}

// NewChunkTID 生成分片传输 ID。
func NewChunkTID() string { return chunk.NewTID() }
