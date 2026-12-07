# gomobile

移动端能力桥接骨架：权限状态机、请求回包配对、通知排程（免打扰与速率上限）、定位采样过滤、能力协商。

- `api/` 对外入口，`Options` 是参数声明处
- `internal/perm/` 未知即排队、授权后放行的状态机
- `internal/bridge/` 带超时与乱序容忍的调用器
- `internal/caps/` 能力位协商：调用前查原生能力，不支持即降级，杜绝老原生白屏
- `internal/notify/` 免打扰时段与每分钟上限
- `internal/loc/` 间隔 / 位移 / 精度三重过滤
- `cmd/gomobile/` 命令行演示

## 能力协商（caps）

老版本原生层没有新的桥接方法，无条件调用会拿到“未实现”或直接挂死到 800ms 超时，页面白屏。
`internal/caps` 在调用前加一道闸门：

1. **方法目录**（`catalog.go`）：每个方法登记代次、是否必须协商、降级路径。未登记方法一律 fail-closed。
2. **协商器**（`negotiator.go`）：探针向原生查一次能力位并缓存；`CallGuarded` 命中缓存即放行，
   不支持则走 `FallbackFunc` 本地降级，没有降级路径返回 `model.ErrUnsupported`，绝不盲调。
3. **缓存三重作废**，不会永久有效：原生版本号变化（热升级）、显式 `Invalidate()`（回前台/进程重建）、TTL（默认 24h）。
   首帧并发探测 single-flight 合并，全程只探一次。
4. **基线方法免协商**：Gen1 的 `vibrate`/`perm.request`/`notify.schedule`/`loc.report` 直接放行，零额外开销。

| 方法 | 代次 | 必须协商 | 降级路径 |
| --- | --- | --- | --- |
| vibrate / perm.request / notify.schedule / loc.report | Gen1 | 否 | 基线，所有原生层具备 |
| deeplink.parse | Gen2 | 是 | 本地 `deeplink.Parse` + https 回退地址 |
| offline.enqueue / drain / merge | Gen2 | 是 | 本地 `offline.Queue`，联网后回灌 |
| audit.report | Gen2 | 是 | 本地 WAL 缓冲，批量补报 |
| graph.query | Gen2 | 是 | 降级子图/空结果 + degraded 标 |
| ssr.render | Gen2 | 是 | 退回 H5 URL 客户端渲染 |
| dataversion.check | Gen2 | 是 | 当前版本放行并延后重试 |
| backfill.run | Gen2 | 是 | 跳过并调度重试 |
| 任何未登记方法 | — | 是（fail-closed） | 禁止盲调 |

模拟流量（1000 次，400 次落在 Gen1 原生、600 次落在 Gen2，新方法占 55%）实测：

- 不协商：白屏 **220/1000 = 22.0%**，每次白屏吃满桥接超时；
- 协商：白屏 **0**，220 次全部本地降级，降级 p50 约百纳秒级、p99 微秒级，无桥接往返；
- 两台设备全程各只探测 1 次，能力位命中缓存。

```
make test
go test -race ./...
go test -bench . ./internal/caps/
go run ./cmd/gomobile demo
```

