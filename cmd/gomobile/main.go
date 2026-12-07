package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"gomobile/api"
	"gomobile/internal/chunk"
	"gomobile/internal/model"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: gomobile demo")
		os.Exit(2)
	}
	dev, err := api.New(api.DefaultOptions())
	if err != nil {
		fmt.Fprintln(os.Stderr, "init failed:", err)
		os.Exit(1)
	}

	executed := 0
	now, err := dev.Perms.Do("camera", func() error { executed++; return nil })
	fmt.Println("before grant:", now, "executed:", executed, "pending:", dev.Perms.Pending("camera"))
	dev.RequestPermission("camera", api.Granted)
	fmt.Println("after grant executed:", executed, "state:", dev.Perms.State("camera"))

	rep, err := dev.Call("vibrate", "short", func(id string) model.Reply {
		return model.Reply{ID: id, Payload: "ok"}
	})
	fmt.Println("bridge:", rep.Payload, "err:", err)

	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 6; i++ {
		_ = dev.Schedule("tip", base)
	}
	fmt.Println("notify queued:", dev.Notify.Len(), "sent:", dev.Notify.Drain(base))

	ok1, why1 := dev.Feed(api.Fix{Lat: 31.2, Lon: 121.5, AccuracyM: 10, AtMS: 1000})
	ok2, why2 := dev.Feed(api.Fix{Lat: 31.20001, Lon: 121.5, AccuracyM: 10, AtMS: 1500})
	fmt.Println("fix1:", ok1, why1, "fix2:", ok2, why2)

	// 大数组分片演示：两万条记录按 8KiB 批编码，经协商后的分片协议环回传输，
	// 零丢包；完整两版对照与尺寸扫描见 `go run ./cmd/chunkreport`。
	recs := chunk.Corpus()
	batches, err := chunk.BatchEncode(recs, dev.Opt.ChunkWantedBytes)
	if err != nil {
		fmt.Fprintln(os.Stderr, "chunk batch encode failed:", err)
		os.Exit(1)
	}
	lb := api.NewChunkLoopback(&chunk.PeerInfo{
		NativeVersion: "gen2-demo", ChunkProto: chunk.ProtocolVersion, MaxChunkBytes: 64 << 10,
	}, nil)
	prof, negRTT, err := dev.ChunkProfile(context.Background(), lb, 0)
	if err != nil {
		fmt.Fprintln(os.Stderr, "chunk negotiate failed:", err)
		os.Exit(1)
	}
	cres, err := dev.ChunkTransfer(context.Background(), api.NewChunkTID(), batches, prof, lb, negRTT)
	if err != nil {
		fmt.Fprintln(os.Stderr, "chunk transfer failed:", err)
		os.Exit(1)
	}
	got, err := chunk.DecodeBatches[chunk.Record](cres.Receiver.Ordered())
	if err != nil {
		fmt.Fprintln(os.Stderr, "chunk decode failed:", err)
		os.Exit(1)
	}
	wantJSON, _ := json.Marshal(recs)
	gotJSON, _ := json.Marshal(got)
	fmt.Printf("chunk: %d 条数组 -> %d 批（单片上限 %d B），桥调用 %d 次，重组 %d 条，一致=%v\n",
		len(recs), len(batches), prof.ChunkBytes, cres.Stats.BridgeCalls, len(got), bytes.Equal(wantJSON, gotJSON))
}
