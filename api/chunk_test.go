package api

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"gomobile/internal/chunk"
)

// 公开入口端到端：两万条记录经 Device 的分片配置、握手协商、分片会话重组，
// 规范化 JSON 后与原语料逐字节一致；往返计数与片数对得上。
func TestDeviceChunked20kEndToEnd(t *testing.T) {
	d := newDev(t)
	if d.Opt.ChunkWantedBytes != chunk.DefaultWantBytes {
		t.Fatalf("默认 ChunkWantedBytes=%d want %d", d.Opt.ChunkWantedBytes, chunk.DefaultWantBytes)
	}

	recs := chunk.Corpus()
	batches, err := chunk.BatchEncode(recs, d.Opt.ChunkWantedBytes)
	if err != nil {
		t.Fatal(err)
	}

	lb := NewChunkLoopback(&chunk.PeerInfo{
		NativeVersion: "gen2-test", ChunkProto: chunk.ProtocolVersion,
		MaxChunkBytes: chunk.MaxChunkBytes,
	}, nil)

	prof, negRTT, err := d.ChunkProfile(context.Background(), lb, 0)
	if err != nil {
		t.Fatal(err)
	}
	if prof.ChunkBytes != chunk.DefaultWantBytes || prof.Legacy {
		t.Fatalf("新原生应协商到默认档: %+v", prof)
	}

	res, err := d.ChunkTransfer(context.Background(), NewChunkTID(), batches, prof, lb, negRTT)
	if err != nil {
		t.Fatal(err)
	}

	got, err := chunk.DecodeBatches[chunk.Record](res.Receiver.Ordered())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(recs) {
		t.Fatalf("重组条数=%d want %d", len(got), len(recs))
	}
	wantJSON, _ := json.Marshal(recs)
	gotJSON, _ := json.Marshal(got)
	if !bytes.Equal(wantJSON, gotJSON) {
		t.Fatal("两万条数组分片重组后 JSON 不一致")
	}

	st := res.Stats
	if st.RetransFrames != 0 || st.NAKRounds != 0 {
		t.Fatalf("零丢包不应重传: %+v", st)
	}
	if st.BridgeCalls != len(batches)+2 {
		t.Fatalf("BridgeCalls=%d want %d（片数+协商+核对）", st.BridgeCalls, len(batches)+2)
	}
	if lb.DeliverCount() != int64(len(batches)) {
		t.Fatalf("Loopback 投递计数=%d want %d", lb.DeliverCount(), len(batches))
	}
	t.Logf("20k E2E: %d 批, BridgeCalls=%d, Go 报告片档=%d", len(batches), st.BridgeCalls, prof.ChunkBytes)
}

// 老原生只认固定尺寸：握手被拒后 Device 给出固定档；按固定档分批传输仍成功，
// 且每个满载帧的整帧线长不超过老槽位。
func TestDeviceChunkLegacyFallback(t *testing.T) {
	d := newDev(t)
	recs := chunk.Corpus()

	lb := NewChunkLoopback(&chunk.PeerInfo{
		NativeVersion: "gen1-old", ChunkProto: 0, FixedFrameBytes: chunk.LegacyFrameBytes,
	}, nil)
	prof, rtt, err := d.ChunkProfile(context.Background(), lb, 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	if !prof.Legacy || prof.ChunkBytes != chunk.LegacyChunkBytes() || prof.WireLimit != chunk.LegacyFrameBytes {
		t.Fatalf("老原生回退档错误: %+v", prof)
	}
	if rtt != 1 {
		t.Fatalf("失败握手应计 1 次往返，实际 %d", rtt)
	}

	batches, err := chunk.BatchEncode(recs, prof.ChunkBytes)
	if err != nil {
		t.Fatal(err)
	}
	// 逐帧核对线长（用真实 TID 宽度）。
	for i, b := range batches {
		f := chunk.NewDataFrame("t-api-legacy-00000001", i, len(batches), b)
		if size := f.WireSize(); size > prof.WireLimit {
			t.Fatalf("第 %d 帧线长 %d 超过老原生槽位 %d", i, size, prof.WireLimit)
		}
	}

	res, err := d.ChunkTransfer(context.Background(), NewChunkTID(), batches, prof, lb, rtt)
	if err != nil {
		t.Fatal(err)
	}
	got, err := chunk.DecodeBatches[chunk.Record](res.Receiver.Ordered())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(recs) {
		t.Fatalf("老原生路径重组条数=%d", len(got))
	}
}

// 能力探针路径：已有能力位时零握手直接定档。
func TestDeviceChunkProfileForPeer(t *testing.T) {
	d := newDev(t)
	p := d.ChunkProfileForPeer(chunk.PeerInfo{
		NativeVersion: "gen2-2.0", ChunkProto: 1, MaxChunkBytes: 16 << 10,
	}, 64<<10)
	if p.ChunkBytes != 16<<10 || !p.Negotiated {
		t.Fatalf("探针协商应取 min(64K,16K): %+v", p)
	}
}
