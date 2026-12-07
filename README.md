# gomobile

移动端能力桥接骨架：权限状态机、请求回包配对、通知排程（免打扰与速率上限）、定位采样过滤。

- `api/` 对外入口，`Options` 是参数声明处
- `internal/perm/` 未知即排队、授权后放行的状态机
- `internal/bridge/` 带超时与乱序容忍的调用器
- `internal/notify/` 免打扰时段与每分钟上限
- `internal/telemetry/` 送达链路异步埋点与归因核算
- `internal/loc/` 间隔 / 位移 / 精度三重过滤
- `cmd/gomobile/` 命令行演示

## 通知送达埋点

一条通知从发送到点击必须能按同一个消息号（`MsgID`）串起来：

| 环节 | 含义 | 送达证明必需 | 归因必需 |
| --- | --- | --- | --- |
| `Enqueued` | 已排入待发队列 | 否 | 否 |
| `Dispatched` | 已交给推送通道 | 是 | 是 |
| `Delivered` | 设备侧确认到达 | 是 | 是 |
| `Clicked` | 用户点击，落地页透传消息号 | 否 | 是 |
| `Failed` | 本次尝试失败，重试不换号 | 否 | 否 |

- 缺 `Dispatched` 或 `Delivered` 任意一段，送达率与后段归因都断链。
- 埋点走有界缓冲 + 单后台协程，`Record` 只做非阻塞投递；缓冲满丢的是埋点，不是通知。
- 重试必须用 `RetryNotification` 沿用原消息号，同一段只记一次，`Attempt` 递增。
- `DeliveryReport()` 给出归因覆盖率、送达率、无法归因占比与上报量。


```
make test
go run ./cmd/gomobile demo
```
