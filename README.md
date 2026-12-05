# gomobile

移动端能力桥接骨架：权限状态机、请求回包配对、通知排程（免打扰与速率上限）、定位采样过滤、深链解析。

- `api/` 对外入口，`Options` 是参数声明处
- `internal/thread/` 主线程派发器：串行队列 + 同 key 合并 + 有界背压
- `internal/perm/` 未知即排队、授权后放行的状态机
- `internal/bridge/` 带超时与乱序容忍的调用器
- `internal/notify/` 免打扰时段与每分钟上限
- `internal/loc/` 间隔 / 位移 / 精度三重过滤
- `internal/deeplink/` 深链解析与回退路径
- `cmd/gomobile/` 命令行演示

## 线程模型

原生回调的线程归属未定义时，界面更新的安全性取决于调用方所在线程：回调落到
工作线程会偶发崩溃，跨线程刷新状态又会导致动画抖动。所有触碰界面状态的回调
统一经 `thread.Dispatcher` 派发到主线程，共五个触点：

| 触点 | 入口 | 派发方式 |
| --- | --- | --- |
| 授权放行 | `perm.Machine.Set` | `Post` |
| 桥接回包 | `bridge.Caller.Deliver` | `Post` |
| 通知发出 | `notify.Scheduler.Drain` | `Post`（不可合并，失败留队重试） |
| 定位上报 | `loc.Sampler.Feed` | `PostCoalesce`（同 key 折叠为最新一帧） |
| 深链跳转 | `api.Device.OpenLink` | `Post`（纯解析仍在调用线程） |

- 高频的定位回调走合并键，排队期间同 key 只保留最新 `Fix`，队列长度不增长。
- 普通任务有界队列满时返回 `ErrQueueFull` 并计入 `Dropped()`，绝不回退到
  调用线程补执行，避免重新引入线程不亲和。
- `New` 不注入派发器（回退 `Direct`，命令行/测试用）；真机走 `NewWithMain`。

```
make test
go run ./cmd/gomobile demo
```
