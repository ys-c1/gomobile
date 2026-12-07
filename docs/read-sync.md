# 通知已读跨设备同步

## 1. 问题

手机上已经看过的通知，平板上仍显示未读，用户以为没处理过、又点了一遍。
根因是已读状态只存在本机（各设备一张本地已读表），没有服务端事实，也没有跨设备拉取。
题设观测：**重复阅读占比 31%**（每 1000 次阅读动作里有 310 次是同一通知在另一台设备上的重复处理）。

目标：

1. 已读必须落到服务端，且每台设备按自己的游标拉取；
2. 离线时的已读本机立即显示，操作排队、联网补传，不能等联网才可见；
3. 同步带时间戳，晚到的旧状态不能盖掉新状态（LWW）；
4. 用户可手动重试；弱网下同步有硬超时与失败态，不能一直转圈；
5. 用同一批轨迹把“同步 / 不同步”两版摊开，核对重复点击差值与拉取耗时差值。

实现位于 `internal/readsync/`，实验入口 `cmd/readsyncexp/`，图在 `artifacts/charts/`。

## 2. 必须同步的已读字段集合

一条已读事实（`Receipt`）的字段协议如下。**最小必填集合是 5 个字段**
（`readsync.RequiredFields`，`Receipt.Validate()` 强制校验，缺任一个返回 `model.ErrBadOption`）：

| 字段 | JSON key | 必须 | 产生方 | 作用 |
|---|---|---:|---|---|
| 账号 ID | `user_id` | ✅ | 客户端配置 | 回执隔离域；同一账号下手机/平板共享同一份已读 |
| 通知全局 ID | `notification_id` | ✅ | 服务端消息 ID | 已读状态主键之一，定位“哪条通知” |
| 设备 ID | `device_id` | ✅ | 客户端配置 | 证明是哪台设备读的；Pull 时标识拉取设备、按设备统计 |
| 幂等键 | `op_id` | ✅ | 客户端生成（`op-<device>-<seq>`） | 一次“首次已读意图”一个；补传/超时重试原样携带，服务端去重 |
| 阅读时间戳 | `read_at_ms` | ✅ | 客户端（用户真实阅读时刻，Unix 毫秒） | LWW 的事件时间排序键，判定晚到状态新旧 |
| 设备内序号 | `client_seq` | 建议 | 客户端单调递增 | 同设备断网期间多条已读的先后兜底（LWW 第三排序键） |
| 已读来源 | `source` | 建议 | 客户端 | `tap/action/swipe/batch/auto`，用于分析与分流 |
| 服务端版本 | `version` | 服务端分配 | 服务端 | 每用户单调递增的状态版本，也是 Pull 游标；LWW 第二排序键 |
| 服务端落库时间 | `server_at_ms` | 服务端分配 | 服务端 | 证明“已读确实落到服务端”的服务端时间戳 |

设计要点：

- **状态主键是 `(user_id, notification_id)`**，不是设备。已读是账号级事实：手机读了，平板就应是已读；
  `device_id` 记录来源而不是把状态按设备拆开。
- **`op_id` 是重试安全的关键**：网络超时时客户端不知道服务端是否收到，重发同一 `op_id`，
  服务端命中幂等表直接回首次 Ack，不新增版本、不产生第二条状态。
- **时间戳双轨**：`read_at_ms` 是事件时间（可能受设备时钟影响），`version`/`server_at_ms`
  是服务端全序。冲突判定先用事件时间，同刻再用服务端版本，避免时钟偏差导致乱序。

## 3. 协议与时序

```
设备 Manager（每台一个，固定 user_id + device_id）
  │ MarkRead(nid)  ── 1) Store.Apply(receipt)   本机立即已读，UI 即刻更新（离线同样）
  │                 └─ 2) Outbox.Add(receipt)  按 op_id 去重，状态 pending
  │
  │ SyncOnce / Retry（用户点重试、前台、定时 tick）
  │   ├─ PostRead([receipt...])  ──▶ 服务端：Validate → op_id 幂等表
  │   │                              → (user,nid) 最新表做 LWW
  │   │                              → 前进则分配 version、追加版本日志
  │   │                              ◀── []PostAck{op_id 回显, applied, 权威 receipt}
  │   └─ Pull(user, device, cursor) ──▶ 服务端：版本日志中 version>cursor 的增量（limit 分页）
  │                                  ◀── PullBatch{next_cursor, has_more, receipts}
  │        本机对每条 receipt 做 LWW Apply，然后推进 cursor
  └─ 状态机：Idle → Syncing → OK / Failed；离线直接 Offline
```

- **按设备拉取**：每台设备持久化自己的 `cursor`（最近应用的 `version`），
  Pull 请求带 `device_id` 与游标；服务端维护的是**按用户递增**的版本日志，
  所以同一账号的所有设备最终收敛到同一已读集合，而各自的拉取进度互不影响。
- **重复点击在状态层被吸收**：`MarkRead` 先查本机已读表，已读则返回
  `Changed=false, Reason=already-read`，不生成新 `op_id`、不入 outbox、不发请求。
  这是“同步后重复点击”归零的第一道保证；`op_id` 幂等是第二道（覆盖重试/重复投递）。
- 传输边界是 `Transport` 接口（`PostRead` / `Pull`）。实验与测试用内存 `Server`
  （可注入延迟、故障、阻塞）；生产可由原生 HTTP 层或 `internal/bridge` 的
  `read.post` / `read.pull` 桥接实现，载荷即上述 JSON。

## 4. 时间戳与 LWW：晚到的旧状态不能盖新状态

合并全序（`IsNewer`）：`read_at_ms` 大者新 → 相同则 `version` 大者新 →
再相同则 `client_seq` 大者新 → 最后 `op_id` 字典序兜底（确定性）。

服务端收到回执时：若 `(user,nid)` 已有更新状态，旧回执 **Ack 确认投递但 `applied=false`**，
不推进状态、不追加版本日志，Ack 回当前权威回执；客户端据此对账，本机 `Store.Apply` 同样 LWW。
场景测试 `scenarioStaleLWW` 验证：`read_at=1000` 先生效，`read_at=500` 的旧回执晚到，
服务端与本机都保持 1000。

## 5. 离线补传、手动重试与弱网不转圈

- **离线立即显示**：`MarkRead` 是纯本地操作，先写 `Store` 再入 `Outbox`，不阻塞网络；
  实验场景中离线标记 40 条，本机已读数立刻是 40，outbox 待发 40。
- **补传**：`SetOnline(true)` 后 `Retry`/`SyncOnce` 批量 `PostRead`；成功按 Ack 把条目置 `sent`
  并用服务端权威回执对账；失败条目 `failed`，记录尝试次数与指数退避
  （`Backoff`：base·2^attempt，封顶 30s），后台自动泵按 `next_retry_at` 取，
  用户手动重试 `force=true` 立即忽略退避。
- **不一直转圈**：每轮同步用 `context.WithTimeout(RequestTimeout)`（默认 2s，可配）包住
  Post/Pull；超时或传输错误后状态回到 `Failed` 并带 `LastError`。`StatusLine()` 是 UI 契约：
  - `Syncing` → “正在同步已读…”（唯一允许转圈的状态，且必然在超时内结束）；
  - `Failed` → “同步失败（\<原因\>），可点击重试；待补传 N 条”（重试按钮绑定 `Retry`）；
  - `Offline` → “当前离线：N 条已读已在本机生效，联网后自动补传”；
  - `OK` → “已读已同步 · HH:MM:SS”。
  测试用永久阻塞传输 + 60ms 超时验证：`Retry` 在约一个超时内返回、状态为 `Failed`。
- **并发**：`SyncOnce` 用 `TryLock` 串行化，UI 重复触发不会并发打服务端；已有一轮在跑时直接返回。

## 6. 两版对照实验与差值核对

`go run ./cmd/readsyncexp` 用**同一批确定性轨迹**喂两版（`BuildTrace` 固定构造、可复现）：

- 810 条通知：310 条在手机/平板各读一次（重复组）、380 条只在一台设备读（单读组）、120 条窗口内未读；
- 共 1000 次点击动作；重复组第二次阅读与首次间隔 ≥2 小时，远大于 10 分钟同步 tick，
  同步版有充足时间收敛。

| 指标 | 不同步（现状） | 同步（本实现） |
|---|---:|---:|
| 原始点击事件 | 1000 | 1000（同一批） |
| 本机状态前进的点击 | 1000 | 690 |
| 跨设备重复阅读 | **310** | **0** |
| 重复阅读占比 | **31.0%（310/1000，复现题给三成一）** | **0.0%** |
| 命中本机已读的重复点击（幂等吸收） | 0 | 310 |
| 服务端权威已读数 | 0（无服务端） | 690 |
| Post / Pull 调用 | 0 / 0 | 643 / 908（含 690 次读后即时同步 + 218 次周期 tick；Post 因同刻合并批量为 643） |
| 同步错误 | — | 0 |

**重复点击差值**：`ΔrepeatReads = 310 − 0 = 310`，即 310 次跨设备重复处理全部消除；
这 310 个相同手势在同步版全部走本机 `MarkRead` 幂等路径（`already-read`），零新回执、零服务端写入。

**拉取耗时差值**（`artifacts/data/readsync.json` 的 `latencyProbe` / `dupClickBench`，
每次运行的精确值以 JSON 为准，下列为本次落盘运行并取整）：

- 拉取延迟探针：内存服务端注入 8~11ms 抖动，30 次 Pull 实测均值约 **10.7ms**、p50 **10.26ms**、
  p95 **12.27ms**、max 12.36ms；20 次 Post 均值约 10.6ms、p95 约 12.2ms。
- 重复点击本机幂等路径：50,000 次循环微基准 **≈115 ns/次**（多次运行在 104~160ns；
  `go test -bench` 独立基准约 104 ns/op）。
- 单次耗时差：拉取 p50 比重复点击慢约 **8.9 万倍**（本次 JSON 为 89,170×），
  绝对差约 **10.3 ms/次**；但重复点击根本不触发拉取（本机表命中即返回），
  所以这个差值是“热路径不该走网络”的量化依据。

**成本对账**（`costModel` 中 1.5s/次重复处理为显式假设，计数与延迟均为实测/模拟实测）：

- 不同步版重复处理浪费：310 × 1500ms = **465,000 ms（约 7.75 分钟）**；
- 同步版建模传输成本：908 Pull × 探针均值 + 643 Post × 探针均值 ≈ **16,576 ms**
  （按调用次数 × 实测均值的串行上界口径；真实多设备、跨 18 小时窗口且可合并/退避）；
- 310 次重复点击本机成本 ≈ **0.036 ms**；
- **净省 ≈ 448,424 ms（约 7.5 分钟/标定窗口）**。

四个保障场景全部通过：离线 40 条即时显示并补传、LWW 旧状态拦截、
故障后手动重试恢复 + 80ms 超时边界 + 离线状态、同 `op_id` 幂等重放不增版本。
整个实验共 **26 项核对全部通过**（`Report.AllPass`，CLI 失败时退出码非 0）。

图（`python3 analysis/plot.py`）：

- `artifacts/charts/readsync1_versions.png`：两版重复率与 1000 次点击去向；
- `artifacts/charts/readsync2_delta.png`：重复点击 vs 拉取耗时对数对比 + 成本对账；
- `artifacts/charts/readsync3_latency.png`：30 次 Pull 延迟分布与 p50/p95。

复现：

```bash
make test                 # vet + 全部单测，TestExperimentTwoVersions 会真实跑一遍实验并断言 31%/差值
go run ./cmd/readsyncexp  # 重算 artifacts/data/readsync.json（26 项核对）
python3 analysis/plot.py  # 重绘三张图
make bench                # 重复点击 / 首次已读 / 拉取基准
```

## 7. 测试布局

- `fields`/`merge`/`outbox` 单测：字段集合契约、校验、LWW 全序、Store、outbox 去重/退避；
- `client_test.go`：首读即时 + 连点吸收、手机→服务端→平板游标收敛、离线补传、
  故障后手动重试与状态文案、60ms 超时硬边界、旧 Pull 不回退、OpID 幂等；
- `sim_test.go`：完整对照实验，断言 31.0% 标定、同步版 0 重复、310 次吸收、
  延迟差倍数与净收益、4 个场景；轨迹确定性测试；
- `bench_test.go`：`BenchmarkDuplicateClick` / `BenchmarkMarkReadNew` / `BenchmarkPullInMemory`。

## 8. 生产接入备注

- `Transport` 用真实 HTTP（或 `internal/bridge` 桥接原生网络）替换 `Server`；
  报文 schema 即第 2 节字段，建议服务端在 Post 响应里带回权威回执、在 Pull 支持 `limit` 分页。
- 设备侧把 `Store`/`Outbox`/`cursor` 落到本地持久化（本骨架为内存实现，接口已按可替换设计）；
  启动时先 Pull 再渲染，前台切换与网络恢复事件触发 `Retry`，周期同步用退避后的 `Pending(..., force=false)`。
- UI 只绑定 `Snapshot().State` 与 `StatusLine()`：转圈仅出现在 `StateSyncing`，
  `StateFailed` 显示重试按钮，`StateOffline` 显示“已本机标记、待补传”。
