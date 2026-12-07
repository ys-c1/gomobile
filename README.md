# gomobile

移动端能力桥接骨架：权限状态机、请求回包配对、通知排程（免打扰与速率上限）、定位采样过滤、大数组分片传输。

- `api/` 对外入口，`Options` 是参数声明处（含 `ChunkWantedBytes`）
- `internal/perm/` 未知即排队、授权后放行的状态机
- `internal/bridge/` 带超时与乱序容忍的调用器
- `internal/notify/` 免打扰时段与每分钟上限
- `internal/loc/` 间隔 / 位移 / 精度三重过滤
- `internal/chunk/` 大数组分片协议：序号/总数、CRC、Nak 选择性重传、大小协商与老原生固定档回退；含两版对照与尺寸扫描
- `cmd/gomobile/` 命令行演示（含两万条分片传输）
- `cmd/chunkreport/` 分片核对报告生成器（JSON + Markdown + 重传 trace）
- `scripts/v8-calibrate.mjs` 页面侧 V8 JSON 成本校准（可选，`node scripts/v8-calibrate.mjs`）

```
make test          # go vet + go test ./...
make race          # 带竞态检测全量测试
make chunkreport   # 跑分片核对，产物写到 artifacts/chunk/
go run ./cmd/gomobile demo
```

## 大数组分片传输（internal/chunk）

**问题**：桥接一次传两万条数组（确定性语料 20000 条 / ≈4.15 MiB），整包序列化在主线程同步完成，页面无响应约 3s；按 60Hz 帧预算折算错过 180 个帧截止点，在反推的 581 帧（≈9.68s）观测窗口里卡顿占比 **31.0%**，与线上观测“三成一”一致。原桥 `Msg{ID, Method, Payload string}` 对参数大小没有上限，也没有分片协议。

**两版摊开（同一语料，`make chunkreport` 实测；页面侧为 3000ms 锚点按字节线性分摊的桥接编码模型，Go 侧为真实计时）**：

| 方案 | 片数 | 每片最多记录 | 页面单片阻塞 max | Go 编码/解码单片 max | 卡顿帧 | 桥调用（次） |
|---|---:|---:|---:|---:|---:|---:|
| 不分片整包 | 1 | 20000 | **3000 ms** | 23.5 / 62.6 ms | **180（31.0%）** | 1 |
| 4 KiB/片 | 1053 | 19 | 2.87 ms | 0.03 / 0.08 ms | 0 | 1055 |
| **6 KiB/片（区间下沿）** | 702 | 29 | 4.34 ms | 0.04 / 0.10 ms | 0 | **704** |
| **8 KiB/片（默认中枢）** | 526 | 39 | 5.78 ms | 0.04 / 0.10 ms | 0 | **528** |
| **12 KiB/片（区间上沿）** | 348 | 59 | 8.67 ms | 0.06 / 0.19 ms | 0 | **350** |
| 16 KiB/片（贴帧上沿，无余量） | 262 | 79 | 11.57 ms | 0.07 / 0.21 ms | 0 | 264 |
| 24 KiB/片（开始跨帧） | 174 | 118 | 17.36 ms | 0.25 / 0.32 ms | 173（29.8%） | 176 |
| 256 KiB/片（近乎整包） | 17 | 1250 | 185 ms | 1.6 / 4.1 ms | 178（30.6%） | 19 |

Go 原生端全部分批的编码/解码总耗时与整包同量级（编码 ~20–24ms、解码 ~56–71ms）：分片不增加总工作量，只把单次阻塞切到帧预算内。另用 Node/V8 同构语料实测纯 `JSON.stringify` 两万条仅 ~15ms（见 `artifacts/chunk/v8-calibration.json`），说明 3s 卡顿来自桥接整包编码/穿越而非 JSON 库本身。

**分片大小区间结论**：

- **推荐新原生协商区间：6–12 KiB 原始负载/片（约 29–59 条记录/批），默认 8 KiB（约 39 条/批）。**
  - 上沿由帧预算决定：`最大单片页面阻塞 + 3ms 常规工作 + 3ms 相位余量 ≤ 16.67ms`，对应片长 ≤ ~12KiB；16KiB 单片 11.6ms 已无余量，24KiB 直接跨帧、卡顿回到 ~30%。
  - 下沿由往返/开销决定：零丢包全新会话 `桥调用 = 片数 + 2`（1 次协商 + 1 次状态核对，按 `bridge.Caller` 一请求一回包模型每片计一次往返）；把调用数预算设为 1024（按 2ms/往返估串行过桥 ≤ ~2s），下沿落在 6KiB（704 次）。8KiB 中枢 528 次、估串行过桥 ~1.1s（片间可异步流水线，主线程不阻塞）。
  - 工程容许外延 4–16 KiB：4KiB 更保守但 ~1055 次调用；16KiB 调用更少但贴帧预算。
- **老原生固定档**：老桥只认固定 4096B 整帧槽位。协议按最坏字段宽度（32 字符 TID、百万级序号）与 96B 安全余量反推单片原始上限 **2901B**（满载帧 3989/4096B），两万条约 **1464 片**；2KiB 更老槽位对应 1365B/片。固定档仍带 Seq/Total/CRC 与同一套 Nak 重传。

**线协议（JSON 帧，可直接放进 `bridge.Msg.Payload`）**：

- 帧字段：`v`（协议版本=1）、`kind`（`hello`/`hello_ack`/`data`/`status`/`nak`/`ack`）、`tid`（一次传输 ID）、`seq`（从 0 起）、`total`（总数）、`size`（原始片字节）、`crc`（CRC32-IEEE）、`data`（原始片 base64）、`missing`（Nak 缺片序号）；协商字段 `want_bytes`/`chunk_bytes`/`peer_version`/`legacy`/`wire_limit`/`proto`。
- 流程：① `hello` 协商 → `hello_ack.chunk_bytes = min(want, 对端上限, 256KiB 硬顶)`；老原生不认识 hello（未实现/超时）或能力位为 Gen1 → 回退固定档（也可用 `ProfileForPeer` 凭能力位零握手定档）。② 发送端按协商片长把**数组元素分批序列化**（`BatchEncode`，每批是独立合法 JSON 数组；不是先整包序列化再切字符串），突发全部 data 帧。③ 接收端按 Seq 落盘、去重、CRC 校验。④ 发送端发 `status` 核对；未齐时对端回 `nak{missing:[...]}`，发送端**只重发列出的序号**，再核对，直到 `ack`；最多 32 轮。
- 故障核对（`make chunkreport` 产物 `artifacts/chunk/chunk-report.md` 与 `retransmit-trace.jsonl`）：注入 5 个指定丢片（含末片）→ 一轮 Nak、**仅重发 5 片**（`RetransmittedSeq=[3 7 12 100 518]`），data 总穿越 524=519+5，重组逐字节一致；注入 2 个坏片（CRC 失败）→ 同样只重发 `[1 2]` 并恢复；两万条数组经 `api.Device` 公开入口端到端 526 批重组 20000 条、规范化 JSON 一致。

**接入方式**：`api.DefaultOptions().ChunkWantedBytes`（默认 8192）；`Device.ChunkProfile(ctx, carrier, want)` 协商、`Device.ChunkTransfer(ctx, tid, batches, prof, carrier, rtt)` 跑会话。`chunk.Carrier` 是帧承载接口（`Deliver` 单向投 data、`Exchange` 跑控制往返），生产环境用 `bridge.Caller` 包一个实现即可；测试/报告用 `chunk.NewLoopback`（内置丢片/坏片注入与计数）。发送端必须逐片发送并在片间让出主线程（await 桥回包或调度 yield），禁止在一个同步循环里连续序列化所有批，否则切分不产生帧间渲染机会。
