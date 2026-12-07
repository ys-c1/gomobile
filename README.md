# gomobile

移动端能力桥接骨架：权限状态机、请求回包配对、通知排程（免打扰与速率上限）、定位采样过滤，
以及通知已读状态的跨设备同步（服务端可证明已读、按设备游标拉取、离线补传、时间戳 LWW、手动重试）。

- `api/` 对外入口，`Options` 是参数声明处
- `internal/perm/` 未知即排队、授权后放行的状态机
- `internal/bridge/` 带超时与乱序容忍的调用器
- `internal/notify/` 免打扰时段与每分钟上限
- `internal/loc/` 间隔 / 位移 / 精度三重过滤
- `internal/deeplink/` 深链解析与回退路径
- `internal/offline/` 离线操作队列、去重与同 ID 冲突合并
- `internal/readsync/` **已读跨设备同步**：必填字段集合、Receipt 校验、LWW 合并、
  本机已读表、补传 outbox（退避/重试）、内存服务端（版本日志 + OpID 幂等 + 故障/延迟注入）、
  两版对照实验与差值核对
- `cmd/gomobile/` 命令行演示（含已读同步的手机→平板一轮）
- `cmd/readsyncexp/` 同步 vs 不同步对照实验，写 `artifacts/data/readsync.json`
- `analysis/plot.py` 由实验 JSON 出三张图到 `artifacts/charts/`
- `docs/read-sync.md` 已读同步设计：必同步字段集合、协议时序、离线/冲突/重试语义与实验数字

```
make test                 # go vet + 全部单测（含实验核对）
go run ./cmd/gomobile demo
go run ./cmd/readsyncexp  # 两版对照 + 26 项核对，产出 artifacts/data/readsync.json
python3 analysis/plot.py  # 产出 artifacts/charts/readsync1..3.png
make bench                # 重复点击 / 首次已读 / 拉取基准
```

## 已读同步要解决的问题

手机上看过的通知，平板上仍显示未读——已读状态只存在本机。题设观测下，
跨设备重复阅读占比 **31%**。`internal/readsync` 把已读落成服务端事实：

1. `MarkRead` 先写本机，界面立即已读（离线也立即显示）；
2. 每条首次已读生成带 `op_id` 与 `read_at_ms` 的 `Receipt` 进入 outbox，联网批量补传；
3. 服务端按 `(user_id, notification_id)` 存最新回执，维护按用户递增的 `version` 日志，
   每台设备带自己的游标 `Pull` 增量；
4. 合并按 `read_at_ms → version → client_seq → op_id` 做 LWW，晚到的旧状态不盖新状态；
5. `SyncOnce/Retry` 带请求硬超时与 `Idle/Syncing/OK/Failed/Offline` 状态，
   弱网下超时即回到失败态并给出手动重试入口，不会一直转圈。

实验在同一批 1000 次点击的标定轨迹（310 条双设备重复 + 380 条单读 + 120 条未读）上：
不同步版重复阅读 310 次（31.0%），同步版为 0，310 次跨设备手势全部被本机幂等路径吸收
（重复点击约 100ns 级/次）；注入 8~11ms 延迟的拉取 p50 ≈ 10.3ms，单次耗时差约 9 万倍。
详见 `docs/read-sync.md` 与 `artifacts/data/readsync.json`。
