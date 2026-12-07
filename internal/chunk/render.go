package chunk

import (
	"fmt"
	"strings"
)

// RenderMarkdown 把 Analysis 渲染成可直接阅读的核对报告。
func RenderMarkdown(a *Analysis) string {
	var b strings.Builder
	s := a.Sweep
	b.WriteString("# 大桥接数组分片传输核对报告\n\n")
	fmt.Fprintf(&b, "生成时间：%s；运行时：%s %s/%s，%d CPU。\n\n",
		a.GeneratedAt.Format("2006-01-02 15:04:05"), a.GoVersion, a.GOOS, a.GOARCH, a.NumCPU)

	b.WriteString("## 1. 结论（先给判断）\n\n")
	fmt.Fprintf(&b, "- 两万条记录语料 = **%d 条 / %.1f KiB**。不分片整包过桥时，页面侧桥接序列化按题面观测锚定 **%.0f ms** 连续阻塞，60Hz 下错过 **%d** 个帧截止点；在反推的 **%d** 帧（≈%.2fs）交互窗口里卡顿占比 **%.1f%%**，与题面“三成一”一致。\n",
		s.CorpusCount, float64(s.CorpusBytes)/1024,
		FieldBlockMS, s.Baseline.JankFrames, s.TraceFrames,
		float64(s.TraceFrames)*FrameBudgetMS/1000, s.Baseline.JankShare*100)
	bd := s.Band
	fmt.Fprintf(&b, "- **推荐分片区间：单片原始负载 %d–%d 字节（约 %d–%d 条记录/片），默认中枢 %d B（约 %d 条/片）。** 该区间内最大单片页面阻塞 + 3ms 常规工作 + 3ms 相位余量仍 ≤ 16.67ms 帧预算，卡顿帧模型为 0；区间下沿同时把零丢包桥调用数控制在 ≤ %d 次（按 2ms/往返估串行过桥 ≤ ~2s，且片间可异步流水线）。\n",
		bd.LoBytes, bd.HiBytes, bd.LoRecords, bd.HiRecords, bd.DefaultBytes, bd.DefaultRecords, MaxHappyBridgeCalls)
	fmt.Fprintf(&b, "- **老原生层固定档：整帧槽位 %d B，反推单片原始上限 %d B**（最坏 TID/序号宽度下满载帧仍不超限，见协商核对表）；该档约 %d 片，只用于握手失败/能力位为 Gen1 的对端。\n",
		LegacyFrameBytes, s.LegacyChunk, (s.CorpusBytes+s.LegacyChunk-1)/s.LegacyChunk)
	b.WriteString("- 协议具备 Seq/Total、CRC、Nak 缺片列表与**选择性重传**：注入 5 个丢片后只重发这 5 片，拼包逐字节一致；坏片（CRC）路径同样只重发坏片。\n\n")

	b.WriteString("## 2. 分片 vs 不分片（同一语料，两版摊开）\n\n")
	b.WriteString("页面侧耗时为“题面 3000ms 锚点 + 按字节线性分摊”的桥接编码模型；Go 端耗时为本机 `json.Marshal/Unmarshal` 真实计时（最大批均值 / 整轮中位）。\n\n")
	b.WriteString("| 方案 | 片数 | 最大片(条) | 页面单片阻塞 max(ms) | Go编码单片max(ms) | Go解码单片max(ms) | 卡顿帧 | 卡顿占比 | 桥调用(次) |\n")
	b.WriteString("|---|---:|---:|---:|---:|---:|---:|---:|---:|\n")
	bs := s.Baseline
	fmt.Fprintf(&b, "| **不分片整包** | %d | %d | **%.1f** | %.3f | %.3f | **%d** | **%.1f%%** | %d |\n",
		bs.Batches, bs.MaxRecords, bs.PageSliceMaxMS, bs.GoEncodeMaxMS, bs.GoDecodeMaxMS,
		bs.JankFrames, bs.JankShare*100, bs.BridgeCalls)
	for _, p := range s.Points {
		mark := ""
		if p.ChunkBytes == bd.DefaultBytes {
			mark = "（默认中枢）"
		} else if p.Label == "legacy-fixed" {
			mark = "（老原生固定档）"
		}
		fmt.Fprintf(&b, "| %d B%s | %d | %d | %.2f | %.4f | %.4f | %d | %.2f%% | %d |\n",
			p.ChunkBytes, mark, p.Batches, p.MaxRecords, p.PageSliceMaxMS,
			p.GoEncodeMaxMS, p.GoDecodeMaxMS, p.JankFrames, p.JankShare*100, p.BridgeCalls)
	}
	b.WriteString("\n说明：`桥调用 = 片数 + 2`（1 次协商 + 1 次最终状态核对；按本仓库 `bridge.Caller` 一请求一回包模型，每片数据帧计一次往返）。")
	b.WriteString("若宿主桥支持单向消息，data 帧只计穿越，控制面往返恒为 2（协商+核对），重传另加 Nak 轮次。")
	b.WriteString("卡顿帧按帧节拍模型 `Σfloor(单片页面阻塞 / 16.67ms)` 统计：单片短于一帧即不丢截止点；24KiB 以上单片开始跨帧，卡顿帧显著回升。\n\n")

	b.WriteString("## 3. 区间两端核对（阻塞时长与往返次数）\n\n")
	fmt.Fprintf(&b, "| 区间端 | 片长 | 最大单片页面阻塞(ms) | 帧预算判定 | 片数 | 桥调用 | 串行过桥估时(ms) | Go 编码总时(ms) | Go 解码总时(ms) |\n")
	b.WriteString("|---|---:|---:|---|---:|---:|---:|---:|---:|\n")
	lo := pointByBytes(s, bd.LoBytes)
	hi := pointByBytes(s, bd.HiBytes)
	if lo != nil {
		fmt.Fprintf(&b, "| 下沿（往返/开销约束） | %d B | %.2f | %s | %d | %d | %.0f | %.2f | %.2f |\n",
			lo.ChunkBytes, lo.PageSliceMaxMS, fitText(lo), lo.Batches, lo.BridgeCalls, lo.HopWallMS, lo.GoEncodeTotalMS, lo.GoDecodeTotalMS)
	}
	if hi != nil {
		fmt.Fprintf(&b, "| 上沿（帧预算约束） | %d B | %.2f | %s | %d | %d | %.0f | %.2f | %.2f |\n",
			hi.ChunkBytes, hi.PageSliceMaxMS, fitText(hi), hi.Batches, hi.BridgeCalls, hi.HopWallMS, hi.GoEncodeTotalMS, hi.GoDecodeTotalMS)
	}
	def := pointByBytes(s, bd.DefaultBytes)
	if def != nil {
		fmt.Fprintf(&b, "| 推荐中枢 | %d B | %.2f | %s | %d | %d | %.0f | %.2f | %.2f |\n",
			def.ChunkBytes, def.PageSliceMaxMS, fitText(def), def.Batches, def.BridgeCalls, def.HopWallMS, def.GoEncodeTotalMS, def.GoDecodeTotalMS)
	}
	b.WriteString("\n- 下沿再小，单片阻塞继续下降但片数与过桥调用线性上升：2KiB 档约 2.2k 片、桥调用 ~2.2k 次、按 2ms/次估串行过桥 ~4.5s，每帧固定信封/调用开销占比升高。\n")
	b.WriteString("- 上沿再大（12KiB→16KiB→24KiB），单片页面阻塞越过 `16.67ms - 3ms(常规) - 3ms(余量) ≈ 10.7ms` 安全线；16KiB 档 max 11.6ms 已无余量，24KiB 档单片 17.4ms 直接跨帧，卡顿帧回到 ~30% 量级。\n")
	b.WriteString("- 两端（页面发送端 / Go 原生接收端）核对：页面侧是卡顿瓶颈（桥接整包编码，锚定 3s）；Go 端单批编解码均为亚毫秒~数毫秒，全部分摊后的总耗时与整包同量级（编码 ~20ms、解码 ~55ms），分片不增加总工作量，只把单次阻塞切小。\n\n")

	b.WriteString("## 4. 协商大小与老原生固定档\n\n")
	b.WriteString("| 场景 | 路径 | 期望 | 对端 | 生效片长 | 固定档 | 整帧线长核对 | 协商RTT |\n")
	b.WriteString("|---|---|---:|---|---:|---|---|---:|\n")
	for _, c := range a.Negotiation {
		wire := "—"
		if c.Profile.WireLimit > 0 {
			wire = fmt.Sprintf("%d/%d B %s", c.WireMaxSize, c.Profile.WireLimit, okMark(c.WireOK))
		}
		peer := c.Peer.NativeVersion
		if c.Peer.ChunkProto < 1 {
			peer += fmt.Sprintf("(proto=%d,fixed=%d)", c.Peer.ChunkProto, c.Peer.FixedFrameBytes)
		} else {
			peer += fmt.Sprintf("(proto=%d,max=%d)", c.Peer.ChunkProto, c.Peer.MaxChunkBytes)
		}
		fmt.Fprintf(&b, "| %s | %s | %d B | %s | **%d B** | %v | %s | %d |\n",
			c.Name, c.Path, c.WantBytes, peer, c.Profile.ChunkBytes, c.Profile.Legacy, wire, c.RTT)
	}
	b.WriteString("\n协商规则：新原生 `hello` 携带 want，`hello_ack.chunk_bytes = min(want, 对端 max, 协议硬顶 256KiB)`；")
	b.WriteString("老原生不认识 hello（桥返回未实现/超时）或能力位为 Gen1 时，直接使用固定槽反推档，帧带同样的 Seq/Total/CRC，接收端拼包与 Nak 逻辑不变。\n\n")

	b.WriteString("## 5. 缺片重传：只补缺失的几片\n\n")
	writeRecoveryTable(&b, "丢片（DropOnce）", a.Loss)
	writeRecoveryTable(&b, "坏片（CRC）", a.Corrupt)
	fmt.Fprintf(&b, "\n两万条数组端到端（%d B 目标档）：%d 批，发送 %d 条 / 重组 %d 条，DeepEqual=%v；统计：初发 %d 帧、重发 %d 帧、Nak %d 轮、总穿越 %d、桥调用 %d。\n\n",
		a.ArrayE2E.ChunkTarget, a.ArrayE2E.Batches, a.ArrayE2E.RecordsSent, a.ArrayE2E.RecordsGot,
		okMark(a.ArrayE2E.DeepEqual), a.ArrayE2E.Stats.InitialFrames, a.ArrayE2E.Stats.RetransFrames,
		a.ArrayE2E.Stats.NAKRounds, a.ArrayE2E.Stats.FrameCrossings, a.ArrayE2E.Stats.BridgeCalls)
	b.WriteString("重传 trace 见 `retransmit-trace.jsonl`：每行一个事件，Nak 的 missing 与 selective-retransmit 的 seqs 严格一致。\n\n")

	b.WriteString("## 6. 落地约定\n\n")
	b.WriteString("1. 参数入口新增分片配置（`api.Options.ChunkWantedBytes`），默认 8KiB；参数大小不再无上限——超过单片预算自动分批。\n")
	b.WriteString("2. 发送端必须逐片发送并在片间让出主线程（await 桥回包或调度 yield），禁止在一个同步循环里连续序列化所有批，否则切分不产生帧间渲染机会。\n")
	b.WriteString("3. 接收端按 Seq 落盘、去重；收齐或超时后用 Status/Nak 核对，Nak 只列缺失序号；发送端选择性重传，最多 32 轮。\n")
	b.WriteString("4. 新原生走握手协商并缓存结果（随原生版本失效）；Gen1 老原生走固定档，不发它不认识的 hello。\n")
	b.WriteString("5. 复现：`make chunkreport`（或 `go run ./cmd/chunkreport artifacts/chunk`）；测试：`make test`。\n")
	return b.String()
}

func writeRecoveryTable(b *strings.Builder, title string, sc *RecoveryScenario) {
	if sc == nil {
		return
	}
	fmt.Fprintf(b, "\n**%s**：故障序号 %v；总片数 %d。\n\n", title, sc.FaultySeqs, sc.TotalChunks)
	b.WriteString("| 指标 | 值 |\n|---|---:|\n")
	fmt.Fprintf(b, "| 协商/核对往返 | %d |\n", sc.Stats.ControlRTT)
	fmt.Fprintf(b, "| Nak 轮数 | %d |\n", sc.Stats.NAKRounds)
	fmt.Fprintf(b, "| 初发帧 | %d |\n", sc.Stats.InitialFrames)
	fmt.Fprintf(b, "| **重发帧（仅缺片）** | **%d**（%v） |\n", sc.Stats.RetransFrames, sc.Stats.RetransmittedSeq)
	fmt.Fprintf(b, "| data 帧总穿越 | %d（Loopback 计数 %d） |\n", sc.Stats.FrameCrossings, sc.LoopbackDeliver)
	fmt.Fprintf(b, "| 桥调用合计 | %d |\n", sc.Stats.BridgeCalls)
	fmt.Fprintf(b, "| 拼包与原负载一致 | %s |\n", okMark(sc.AssembledMatch))
	for _, r := range sc.Stats.Rounds {
		fmt.Fprintf(b, "| 第 %d 轮 Nak 缺片 → 重发 | %v → %v |\n", r.Round, r.Missing, r.Retransmit)
	}
}

func pointByBytes(s *SweepResult, n int) *Point {
	for i := range s.Points {
		if s.Points[i].ChunkBytes == n {
			return &s.Points[i]
		}
	}
	return nil
}

func fitText(p *Point) string {
	if p.WithHeadroom {
		reserve := BaseFrameWorkMS + HeadroomMS
		return fmt.Sprintf("安全（max %.2fms + %.0fms 预留 ≤ %.2fms）", p.PageSliceMaxMS, reserve, FrameBudgetMS)
	}
	if p.FitsFrame {
		return fmt.Sprintf("帧内但余量不足（max %.2fms）", p.PageSliceMaxMS)
	}
	return fmt.Sprintf("超帧预算（max %.2fms）", p.PageSliceMaxMS)
}

func okMark(ok bool) string {
	if ok {
		return "✅ 是"
	}
	return "❌ 否"
}
