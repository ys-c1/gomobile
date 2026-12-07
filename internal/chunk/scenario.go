package chunk

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
)

// RecoveryScenario 是一次带故障的真实协议跑次结果（经 Loopback 全链路）。
type RecoveryScenario struct {
	Name             string `json:"name"`
	Fault            string `json:"fault"`
	ChunkSize        int    `json:"chunk_size"`
	TotalChunks      int    `json:"total_chunks"`
	FaultySeqs       []int  `json:"faulty_seqs"`
	Stats            Stats  `json:"stats"`
	AssembledMatch   bool   `json:"assembled_match"`
	ReceiverGot      int    `json:"receiver_got"`
	LoopbackDeliver  int64  `json:"loopback_deliver_frames"`
	LoopbackExchange int64  `json:"loopback_exchanges"`
}

// NegotiationCase 是一个协商场景的核对结果。
type NegotiationCase struct {
	Name        string   `json:"name"`
	Path        string   `json:"path"` // handshake / probe
	WantBytes   int      `json:"want_bytes"`
	Peer        PeerInfo `json:"peer"`
	Profile     Profile  `json:"profile"`
	WireOK      bool     `json:"wire_within_limit"`
	WireMaxSize int      `json:"wire_max_size"`
	RTT         int      `json:"negotiation_rtt"`
	Note        string   `json:"note,omitempty"`
}

// ArrayE2EResult 是两万条数组按批传输的端到端核对。
type ArrayE2EResult struct {
	ChunkTarget   int   `json:"chunk_target_bytes"`
	Batches       int   `json:"batches"`
	RecordsSent   int   `json:"records_sent"`
	RecordsGot    int   `json:"records_got"`
	DeepEqual     bool  `json:"deep_equal"`
	Stats         Stats `json:"stats"`
	MaxBatchBytes int   `json:"max_batch_bytes"`
	MaxRecords    int   `json:"max_records_per_batch"`
}

// RunRecoveryScenario 用确定性丢片验证“只重发缺片”：
// 指定序号首次投递被丢，其余正常；协议应一轮 Nak 只重发这几片，拼包字节一致。
func RunRecoveryScenario() *RecoveryScenario {
	const want = DefaultWantBytes
	payload, _ := CorpusJSON()
	chunks := SplitBytes(payload, want)
	faulty := []int{3, 7, 12, 100, len(chunks) - 1}
	lb := NewLoopback(&PeerInfo{NativeVersion: "gen2", ChunkProto: ProtocolVersion, MaxChunkBytes: 64 << 10}, DropOnce(faulty...))
	neg := NewNegotiator()
	prof, negRTT, err := neg.Negotiate(context.Background(), lb, want)
	if err != nil {
		panic(err)
	}
	tid := NewTID()
	res, err := Run(context.Background(), tid, chunks, prof, lb, negRTT)
	if err != nil {
		panic(err)
	}
	got, err := res.Receiver.Assemble()
	if err != nil {
		panic(err)
	}
	return &RecoveryScenario{
		Name: "丢片选择性重传", Fault: "drop-once", ChunkSize: prof.ChunkBytes,
		TotalChunks: len(chunks), FaultySeqs: faulty, Stats: res.Stats,
		AssembledMatch:  reflect.DeepEqual(got, payload),
		ReceiverGot:     res.Receiver.Received(),
		LoopbackDeliver: lb.DeliverCount(), LoopbackExchange: lb.ExchangeCount(),
	}
}

// RunCorruptScenario 验证坏片（CRC 失败）同样进入缺失集合并只重发该片。
func RunCorruptScenario() *RecoveryScenario {
	const want = DefaultWantBytes
	// 造一段足够多的确定性字节，切出若干片。
	buf := make([]byte, want*3+123)
	for i := range buf {
		buf[i] = byte(i * 7)
	}
	chunks := SplitBytes(buf, want)
	faulty := []int{1, 2}
	lb := NewLoopback(&PeerInfo{NativeVersion: "gen2", ChunkProto: ProtocolVersion}, CorruptOnce(faulty...))
	prof, negRTT, err := NewNegotiator().Negotiate(context.Background(), lb, want)
	if err != nil {
		panic(err)
	}
	res, err := Run(context.Background(), NewTID(), chunks, prof, lb, negRTT)
	if err != nil {
		panic(err)
	}
	got, err := res.Receiver.Assemble()
	if err != nil {
		panic(err)
	}
	return &RecoveryScenario{
		Name: "坏片 CRC 重传", Fault: "corrupt-once", ChunkSize: prof.ChunkBytes,
		TotalChunks: len(chunks), FaultySeqs: faulty, Stats: res.Stats,
		AssembledMatch: reflect.DeepEqual(got, buf), ReceiverGot: res.Receiver.Received(),
		LoopbackDeliver: lb.DeliverCount(), LoopbackExchange: lb.ExchangeCount(),
	}
}

// RunNegotiationCases 覆盖新原生协商、老原生握手失败回退、能力探针定档、自定义槽位。
func RunNegotiationCases() []NegotiationCase {
	cases := make([]NegotiationCase, 0, 5)
	ctx := context.Background()

	// 1) 新原生：期望 64KiB，对端上限 32KiB → 协商取 32KiB。
	lb1 := NewLoopback(&PeerInfo{NativeVersion: "gen2-2.4.0", ChunkProto: ProtocolVersion, MaxChunkBytes: 32 << 10}, nil)
	p1, rtt1, err := NewNegotiator().Negotiate(ctx, lb1, 64<<10)
	if err != nil {
		panic(err)
	}
	cases = append(cases, checkWire(NegotiationCase{
		Name: "新原生协商取 min(期望, 对端上限)", Path: "handshake", WantBytes: 64 << 10,
		Peer: lb1.Peer, Profile: p1, RTT: rtt1,
		Note: "want=64KiB, peerMax=32KiB → 32KiB",
	}))

	// 2) 新原生：无上限通告，期望 8KiB → 8KiB。
	lb2 := NewLoopback(&PeerInfo{NativeVersion: "gen2-3.0", ChunkProto: ProtocolVersion}, nil)
	p2, rtt2, _ := NewNegotiator().Negotiate(ctx, lb2, DefaultWantBytes)
	cases = append(cases, checkWire(NegotiationCase{
		Name: "新原生按期望档", Path: "handshake", WantBytes: DefaultWantBytes,
		Peer: lb2.Peer, Profile: p2, RTT: rtt2, Note: "want=8KiB → 8KiB",
	}))

	// 3) 老原生：握手不被认识 → 回退 4KiB 固定槽反推档。
	lb3 := NewLoopback(&PeerInfo{NativeVersion: "gen1-1.2", ChunkProto: 0, FixedFrameBytes: LegacyFrameBytes}, nil)
	p3, rtt3, err := NewNegotiator().Negotiate(ctx, lb3, 64<<10)
	if err != nil {
		panic(err) // 握手失败已被 Negotiate 内部吸收为 legacy profile
	}
	cases = append(cases, checkWire(NegotiationCase{
		Name: "老原生握手失败回退固定档", Path: "handshake-fallback", WantBytes: 64 << 10,
		Peer: lb3.Peer, Profile: p3, RTT: rtt3,
		Note: "hello 返回 unsupported → 固定 4096B 帧槽",
	}))

	// 4) 老原生：能力探针直接定档（不发 hello，避免未知方法）。
	info4 := PeerInfo{NativeVersion: "gen1-1.0", ChunkProto: 0, FixedFrameBytes: LegacyFrameBytes}
	p4 := ProfileForPeer(info4, 64<<10)
	cases = append(cases, checkWire(NegotiationCase{
		Name: "老原生能力探针定档", Path: "probe", WantBytes: 64 << 10,
		Peer: info4, Profile: p4, RTT: 0,
		Note: "已有能力位时零握手直接固定档",
	}))

	// 5) 更老的 2KiB 槽位。
	info5 := PeerInfo{NativeVersion: "gen0-0.9", ChunkProto: 0, FixedFrameBytes: 2048}
	p5 := ProfileForPeer(info5, DefaultWantBytes)
	cases = append(cases, checkWire(NegotiationCase{
		Name: "老原生 2KiB 固定槽", Path: "probe", WantBytes: DefaultWantBytes,
		Peer: info5, Profile: p5, RTT: 0, Note: "槽位 2048B → 更保守片长",
	}))
	return cases
}

// checkWire 用一个满载 data 帧核对 legacy profile 的整帧线长不超槽位。
func checkWire(c NegotiationCase) NegotiationCase {
	if c.Profile.WireLimit <= 0 || c.Profile.ChunkBytes <= 0 {
		c.WireOK = true
		return c
	}
	chunk := make([]byte, c.Profile.ChunkBytes)
	for i := range chunk {
		chunk[i] = byte(i)
	}
	f := NewDataFrame("t-wire-check-0000000001", 0, 1000000, chunk)
	// 序号/总数放到最坏宽度再量一次。
	f.Seq = 999999
	f.Total = 1000000
	c.WireMaxSize = f.WireSize()
	c.WireOK = c.WireMaxSize <= c.Profile.WireLimit
	return c
}

// RunArrayE2E 跑两万条记录的分片数组传输并逐记录比对。
func RunArrayE2E(want int, fault FaultFunc) *ArrayE2EResult {
	corpus := Corpus()
	batches, err := BatchEncode(corpus, want)
	if err != nil {
		panic(err)
	}
	lb := NewLoopback(&PeerInfo{NativeVersion: "gen2", ChunkProto: ProtocolVersion, MaxChunkBytes: MaxChunkBytes}, fault)
	prof, negRTT, err := NewNegotiator().Negotiate(context.Background(), lb, want)
	if err != nil {
		panic(err)
	}
	// 注意：BatchEncode 按 want 打包；协商档可能被对端上限调小，
	// 报告场景里 peerMax=MaxChunkBytes 且 want=DefaultWantBytes，二者一致。
	res, err := Run(context.Background(), NewTID(), batches, prof, lb, negRTT)
	if err != nil {
		panic(err)
	}
	ordered := res.Receiver.Ordered()
	got, err := DecodeBatches[Record](ordered)
	if err != nil {
		panic(err)
	}
	maxB, maxRec := 0, 0
	for _, b := range batches {
		if len(b) > maxB {
			maxB = len(b)
		}
		if n, _ := CountRecords(b); n > maxRec {
			maxRec = n
		}
	}
	// map[string]any 里的整数经 JSON 往返会变成 float64，不能用 reflect.DeepEqual
	// 直接比结构体；用规范化后的 JSON 字节比对（数字最短表示一致、map 键排序）。
	wantJSON, _ := json.Marshal(corpus)
	gotJSON, _ := json.Marshal(got)
	return &ArrayE2EResult{
		ChunkTarget: want, Batches: len(batches),
		RecordsSent: len(corpus), RecordsGot: len(got),
		DeepEqual: bytes.Equal(wantJSON, gotJSON),
		Stats:     res.Stats, MaxBatchBytes: maxB, MaxRecords: maxRec,
	}
}
