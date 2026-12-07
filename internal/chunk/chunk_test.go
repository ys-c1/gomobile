package chunk

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestLegacyChunkBudgetFitsSlot(t *testing.T) {
	n := LegacyChunkBytes()
	if n < MinChunkBytes || n > LegacyFrameBytes {
		t.Fatalf("legacy chunk=%d 越界", n)
	}
	// 最坏字段宽度（32 字符 TID、百万级序号）下，满载帧整长必须 ≤ 4096。
	chunk := make([]byte, n)
	for i := range chunk {
		chunk[i] = byte(i % 251)
	}
	f := NewDataFrame(strings.Repeat("t", LegacyTIDLen), 999999, 1000000, chunk)
	if size := f.WireSize(); size > LegacyFrameBytes {
		t.Fatalf("老原生固定档帧长 %d > %d（raw=%d）", size, LegacyFrameBytes, n)
	}
	// 2KiB 槽位反推同样成立。
	n2 := LegacyChunkBytesForWire(2048)
	f2 := NewDataFrame(strings.Repeat("t", LegacyTIDLen), 999, 1000, make([]byte, n2))
	if size := f2.WireSize(); size > 2048 {
		t.Fatalf("2KiB 槽帧长 %d > 2048（raw=%d）", size, n2)
	}
	t.Logf("legacy raw budget: 4096 slot -> %d B (frame %d); 2048 slot -> %d B (frame %d)",
		n, f.WireSize(), n2, f2.WireSize())
}

func TestFrameEncodeDecodeAndCRC(t *testing.T) {
	raw := []byte("hello-chunk-frame-0123456789")
	f := NewDataFrame("tid-1", 2, 5, raw)
	s, err := f.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, data, err := DecodeFrame(s)
	if err != nil {
		t.Fatal(err)
	}
	if got.Seq != 2 || got.Total != 5 || got.CRC != f.CRC || !bytes.Equal(data, raw) {
		t.Fatalf("帧往返不一致: %+v", got)
	}
	// 损坏一个字符 → CRC/格式错误。
	bad := []byte(s)
	bad[len(bad)-5] ^= 0xFF
	if _, _, err := DecodeFrame(string(bad)); err == nil {
		t.Fatal("损坏帧应校验失败")
	}
}

func TestSplitBytes(t *testing.T) {
	payload := bytes.Repeat([]byte("abcdefgh"), 100) // 800B
	chunks := SplitBytes(payload, 128)
	if len(chunks) != 7 { // 128*6=768，最后 32
		t.Fatalf("片数=%d want 7", len(chunks))
	}
	var joined []byte
	for _, c := range chunks {
		if len(c) > 128 {
			t.Fatal("片超过上限")
		}
		joined = append(joined, c...)
	}
	if !bytes.Equal(joined, payload) {
		t.Fatal("拼接不一致")
	}
	if c := SplitBytes(nil, 1024); len(c) != 1 || len(c[0]) != 0 {
		t.Fatal("空负载应得到一个空片")
	}
}

type batchItem struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

func TestBatchEncodeDecodeRoundTrip(t *testing.T) {
	items := make([]batchItem, 300)
	for i := range items {
		items[i] = batchItem{ID: i, Name: "item-xxxxxxxxxxxx"}
	}
	batches, err := BatchEncode(items, 256)
	if err != nil {
		t.Fatal(err)
	}
	if len(batches) < 2 {
		t.Fatalf("应切成多批，实际 %d", len(batches))
	}
	for i, b := range batches {
		if len(b) > 256 {
			t.Fatalf("批 %d 长度 %d 超过预算 256", i, len(b))
		}
		var arr []batchItem
		if err := json.Unmarshal(b, &arr); err != nil {
			t.Fatalf("批 %d 不是合法 JSON 数组: %v", i, err)
		}
	}
	got, err := DecodeBatches[batchItem](batches)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(items) || got[299] != items[299] || got[137] != items[137] {
		t.Fatalf("重组条数/内容不符: got=%d", len(got))
	}
}

func TestReceiverOutOfOrderDupAndNAK(t *testing.T) {
	r := NewReceiver("t", 4)
	chunks := [][]byte{[]byte("a"), []byte("bb"), []byte("ccc"), []byte("dddd")}
	// 乱序投递 0,2,3（缺 1），并重复投 0。
	r.Handle(NewDataFrame("t", 0, 4, chunks[0]), chunks[0])
	r.Handle(NewDataFrame("t", 2, 4, chunks[2]), chunks[2])
	r.Handle(NewDataFrame("t", 3, 4, chunks[3]), chunks[3])
	r.Handle(NewDataFrame("t", 0, 4, chunks[0]), chunks[0])
	if r.Received() != 3 {
		t.Fatalf("去重后应 3 片，实际 %d", r.Received())
	}
	miss := r.Missing()
	if len(miss) != 1 || miss[0] != 1 {
		t.Fatalf("缺失集合应为 [1]，实际 %v", miss)
	}
	if r.Complete() {
		t.Fatal("不应完整")
	}
	if _, err := r.Assemble(); err == nil {
		t.Fatal("未齐时 Assemble 应报错")
	}
	r.Handle(NewDataFrame("t", 1, 4, chunks[1]), chunks[1])
	if !r.Complete() {
		t.Fatal("补齐后应完整")
	}
	got, err := r.Assemble()
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "abbcccdddd" {
		t.Fatalf("拼接错误: %q", got)
	}
}

func TestSessionNoLossCounts(t *testing.T) {
	chunks := SplitBytes(bytes.Repeat([]byte("x"), 4096*10), 1024) // 40 片
	lb := NewLoopback(&PeerInfo{NativeVersion: "gen2", ChunkProto: 1}, nil)
	prof, rtt, err := NewNegotiator().Negotiate(context.Background(), lb, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if prof.ChunkBytes != 1024 || prof.Legacy {
		t.Fatalf("profile=%+v", prof)
	}
	res, err := Run(context.Background(), NewTID(), chunks, prof, lb, rtt)
	if err != nil {
		t.Fatal(err)
	}
	st := res.Stats
	if st.Chunks != 40 || st.InitialFrames != 40 || st.FrameCrossings != 40 {
		t.Fatalf("初发计数错误: %+v", st)
	}
	if st.RetransFrames != 0 || st.NAKRounds != 0 || len(st.Rounds) != 0 {
		t.Fatalf("无丢包不应有重传: %+v", st)
	}
	if st.NegotiationRTT != 1 || st.StatusRTT != 1 || st.ControlRTT != 2 {
		t.Fatalf("往返计数错误: %+v", st)
	}
	if st.BridgeCalls != 42 { // 40 数据 + 协商 + 核对
		t.Fatalf("BridgeCalls=%d want 42", st.BridgeCalls)
	}
	got, err := res.Receiver.Assemble()
	if err != nil || !bytes.Equal(got, bytes.Repeat([]byte("x"), 4096*10)) {
		t.Fatal("拼包不一致")
	}
}

func TestSessionSelectiveRetransmitOnlyMissing(t *testing.T) {
	payload := bytes.Repeat([]byte("bridge-array-"), 2000) // 26KB → 26 片@1KiB
	chunks := SplitBytes(payload, 1024)
	faulty := []int{3, 7, 20}
	lb := NewLoopback(&PeerInfo{NativeVersion: "gen2", ChunkProto: 1, MaxChunkBytes: 64 << 10}, DropOnce(faulty...))
	prof, rtt, err := NewNegotiator().Negotiate(context.Background(), lb, 1024)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Run(context.Background(), NewTID(), chunks, prof, lb, rtt)
	if err != nil {
		t.Fatal(err)
	}
	st := res.Stats
	if st.NAKRounds != 1 {
		t.Fatalf("应一轮 Nak，实际 %d 轮", st.NAKRounds)
	}
	if st.RetransFrames != len(faulty) {
		t.Fatalf("重发帧数=%d want %d", st.RetransFrames, len(faulty))
	}
	if !equalInts(st.RetransmittedSeq, faulty) {
		t.Fatalf("重发序号=%v want %v（必须只补缺片）", st.RetransmittedSeq, faulty)
	}
	if st.FrameCrossings != len(chunks)+len(faulty) {
		t.Fatalf("总穿越=%d want %d", st.FrameCrossings, len(chunks)+len(faulty))
	}
	if len(st.Rounds) != 1 || !equalInts(st.Rounds[0].Missing, faulty) || !equalInts(st.Rounds[0].Retransmit, faulty) {
		t.Fatalf("轮次 trace 错误: %+v", st.Rounds)
	}
	got, err := res.Receiver.Assemble()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("重传后拼包与原负载不一致")
	}
}

func TestSessionCorruptChunkSelectiveResend(t *testing.T) {
	payload := make([]byte, 4096*3+7)
	for i := range payload {
		payload[i] = byte(i * 13)
	}
	chunks := SplitBytes(payload, 4096)
	lb := NewLoopback(&PeerInfo{NativeVersion: "gen2", ChunkProto: 1}, CorruptOnce([]int{1}...))
	prof, rtt, _ := NewNegotiator().Negotiate(context.Background(), lb, 4096)
	res, err := Run(context.Background(), NewTID(), chunks, prof, lb, rtt)
	if err != nil {
		t.Fatal(err)
	}
	if res.Stats.RetransFrames != 1 || !equalInts(res.Stats.RetransmittedSeq, []int{1}) {
		t.Fatalf("坏片应只重发 seq=1: %+v", res.Stats)
	}
	got, err := res.Receiver.Assemble()
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatal("坏片恢复后拼包不一致")
	}
}

func TestNegotiationNewClampsToPeerMax(t *testing.T) {
	lb := NewLoopback(&PeerInfo{NativeVersion: "gen2", ChunkProto: 1, MaxChunkBytes: 32 << 10}, nil)
	p, rtt, err := NewNegotiator().Negotiate(context.Background(), lb, 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	if p.ChunkBytes != 32<<10 || !p.Negotiated || p.Legacy || rtt != 1 {
		t.Fatalf("协商结果错误: %+v rtt=%d", p, rtt)
	}
}

func TestNegotiationLegacyHandshakeFallback(t *testing.T) {
	lb := NewLoopback(&PeerInfo{NativeVersion: "gen1", ChunkProto: 0, FixedFrameBytes: LegacyFrameBytes}, nil)
	p, rtt, err := NewNegotiator().Negotiate(context.Background(), lb, 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Legacy || p.ChunkBytes != LegacyChunkBytes() || p.WireLimit != LegacyFrameBytes {
		t.Fatalf("老原生回退档错误: %+v", p)
	}
	if rtt != 1 { // 失败的 hello 探测也计一次往返
		t.Fatalf("rtt=%d want 1", rtt)
	}
}

func TestProfileForPeerMatrix(t *testing.T) {
	p := ProfileForPeer(PeerInfo{ChunkProto: 1, MaxChunkBytes: 4096}, 64<<10)
	if p.ChunkBytes != 4096 || p.Legacy {
		t.Fatalf("新原生 clamp 错误: %+v", p)
	}
	p2 := ProfileForPeer(PeerInfo{ChunkProto: 0, FixedFrameBytes: 2048}, 8192)
	if !p2.Legacy || p2.ChunkBytes != LegacyChunkBytesForWire(2048) {
		t.Fatalf("老原生探针档错误: %+v", p2)
	}
}

func TestTraceFramesAnchor(t *testing.T) {
	if got := TraceFrames(); got != 581 {
		t.Fatalf("TraceFrames=%d want 581（180/0.31 反推）", got)
	}
	share := float64(JankFramesPaced([]float64{FieldBlockMS})) / float64(TraceFrames())
	if share < 0.30 || share > 0.32 {
		t.Fatalf("基线卡顿占比=%.4f 应≈0.31", share)
	}
}

func TestRunSweepBandAndBaseline(t *testing.T) {
	s := RunSweep()
	if s.CorpusCount != CorpusSize || s.Baseline.JankFrames != 180 {
		t.Fatalf("基线锚点错误: count=%d jank=%d", s.CorpusCount, s.Baseline.JankFrames)
	}
	if s.Baseline.JankShare < 0.30 || s.Baseline.JankShare > 0.32 {
		t.Fatalf("基线占比=%v", s.Baseline.JankShare)
	}
	b := s.Band
	if !(b.LoBytes <= b.DefaultBytes && b.DefaultBytes <= b.HiBytes) {
		t.Fatalf("区间顺序错误: %+v", b)
	}
	def := pointByBytes(s, b.DefaultBytes)
	if def == nil || !def.WithHeadroom || def.JankFrames != 0 {
		t.Fatalf("默认中枢档应在安全区间且零卡顿帧: %+v", def)
	}
	lo := pointByBytes(s, b.LoBytes)
	if lo == nil || lo.BridgeCalls > MaxHappyBridgeCalls {
		t.Fatalf("下沿桥调用超预算: %+v", lo)
	}
	hi := pointByBytes(s, b.HiBytes)
	if hi == nil || !hi.WithHeadroom {
		t.Fatalf("上沿应满足余量: %+v", hi)
	}
	t.Logf("band=%d-%d default=%d (records %d-%d, default %d); legacy=%d",
		b.LoBytes, b.HiBytes, b.DefaultBytes, b.LoRecords, b.HiRecords, b.DefaultRecords, s.LegacyChunk)
}

func TestRunAnalysisArtifactsAndScenarios(t *testing.T) {
	dir := t.TempDir()
	a, err := RunAnalysis(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !a.Loss.AssembledMatch || a.Loss.Stats.RetransFrames != len(a.Loss.FaultySeqs) {
		t.Fatalf("丢片场景未达标: %+v", a.Loss.Stats)
	}
	if !a.Corrupt.AssembledMatch || a.Corrupt.Stats.RetransFrames != len(a.Corrupt.FaultySeqs) {
		t.Fatalf("坏片场景未达标: %+v", a.Corrupt.Stats)
	}
	if !a.ArrayE2E.DeepEqual || a.ArrayE2E.RecordsGot != CorpusSize {
		t.Fatalf("两万条 E2E 不一致: %+v", a.ArrayE2E)
	}
	for _, c := range a.Negotiation {
		if c.Profile.Legacy && !c.WireOK {
			t.Fatalf("协商场景 %s 线长超槽: %+v", c.Name, c)
		}
	}
	for _, p := range []string{a.Paths["report_json"], a.Paths["report_md"], a.Paths["retransmit_trace"]} {
		if p == "" || !fileExists(p) {
			t.Fatalf("报告产物缺失: %s", p)
		}
	}
	var parsed map[string]any
	if b, err := json.Marshal(a); err != nil {
		t.Fatal(err)
	} else if err := json.Unmarshal(b, &parsed); err != nil {
		t.Fatal(err)
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
