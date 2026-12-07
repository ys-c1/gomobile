package chunk

import (
	"context"
	"encoding/json"
	"testing"
)

// BenchmarkCorpusMarshalFull 是不分片基线：两万条一次序列化。
func BenchmarkCorpusMarshalFull(b *testing.B) {
	corpus := Corpus()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = json.Marshal(corpus)
	}
}

// BenchmarkBatchEncode8K 测按 8KiB 预算分批的编码开销。
func BenchmarkBatchEncode8K(b *testing.B) {
	corpus := Corpus()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := BatchEncode(corpus, DefaultWantBytes); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkSession20kLoopback 跑两万条数组 8KiB 分片的完整环回传输（零丢包）。
func BenchmarkSession20kLoopback(b *testing.B) {
	corpus := Corpus()
	batches, err := BatchEncode(corpus, DefaultWantBytes)
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lb := NewLoopback(&PeerInfo{NativeVersion: "gen2", ChunkProto: ProtocolVersion}, nil)
		prof, rtt, err := NewNegotiator().Negotiate(ctx, lb, DefaultWantBytes)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := Run(ctx, NewTID(), batches, prof, lb, rtt); err != nil {
			b.Fatal(err)
		}
	}
}
