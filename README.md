# gomobile

移动端能力桥接骨架：权限状态机、请求回包配对、通知排程（免打扰与速率上限）、定位采样过滤，以及页面异步回调的代次级判活。

- `api/` 对外入口，`Options` 是参数声明处；`Device.Life` 是页面判活器
- `internal/perm/` 未知即排队、授权后放行的状态机；排队回调可挂判活包装器
- `internal/bridge/` 带超时与乱序容忍的调用器
- `internal/notify/` 免打扰时段与每分钟上限
- `internal/loc/` 间隔 / 位移 / 精度三重过滤
- `internal/lifecycle/` 页面回调判活：必须判活集合、销毁/重建代次、丢弃不补发
- `internal/deeplink/` 深链解析与回退路径
- `cmd/gomobile/` 命令行演示（`demo` 全能力、`lifecycle` 判活场景）

```
make test
go run ./cmd/gomobile demo
go run ./cmd/gomobile lifecycle
```

## 页面回调判活（internal/lifecycle）

事故结论：后台任务完成时页面已销毁，回调仍更新已回收的界面，表现为偶发崩溃且代码里没有空指针。统计显示未判活回调贡献了约两成崩溃，判活后为零。因此**所有在页面销毁后仍可能完成的异步回调都必须判活**，并且判活要区分销毁与重建两种状态。

`lifecycle.Guard` 用代次（epoch）建模页面实例，提供与结论一一对应的契约：

1. **必须判活的回调集合**：每个可能在销毁后完成的异步任务先 `Register(kind)` 拿到 `Token`，登记项进入集合；`Outstanding()` / `Snapshot()` 给出集合基数与内容，基数恰等于销毁时刻仍可能完成的异步任务数。回调经 `Fire` 结算后移出集合。
2. **覆盖销毁**：页面 `Destroy()` 后，同代迟到令牌的判活结论为 `ReasonDestroyed`，`Fire` 不执行回调体，计入 `DroppedDestroyed`。
3. **覆盖重建**：页面 `Recreate()` 使代次加一、回到存活；旧代令牌此后完成时结论为 `ReasonStale`，计入 `DroppedStale`。同一个令牌在销毁窗口判 `Destroyed`、重建后改判 `Stale`，两类失效严格区分。
4. **重建后的回调丢弃而不是补发**：被丢弃的回调只保留不含回调体的 `DropRecord` 元数据与计数；Guard 没有回调重放队列，旧任务结果永远不会在新页面上执行。新代令牌正常 `Fire` 即刷新新界面。

接入方式：

```go
g := dev.Life
done := g.Wrap("bridge:vibrate", func() { view.Show(reply.Payload) }) // 登记 + 完成闭包
go func() { r := nativeVibrate(); _ = r; done() }()                    // 后台任务完成时判活

dev.Destroy()   // 页面 onDestroy：之后完成的回调按 destroyed 丢弃
dev.Recreate()  // 页面重建：旧代回调按 stale 丢弃，新代回调不受影响
```

`api.Device` 已在 `New` 中把 `perm.Machine` 的排队唤醒路径接入判活集合：权限结果（原生回调）在页面销毁或重建后才到达时，排队的界面回调会被自动丢弃；其余异步链路（桥接回包、定位、自定义后台任务）用 `Device.LiveCallback` / `Device.FireLive` 在更新界面前判活。

题目要求与验证的对应：

| 要求 | 实现 | 测试 |
| --- | --- | --- |
| 回调必须判活 | `Guard.Fire` / `Wrap` 判活后才执行回调体 | `internal/lifecycle/lifecycle_test.go`、`api/lifecycle_test.go` |
| 必须判活集合 = 销毁后仍可能完成的任务数 | `Register` 集合 + `Outstanding`/`Snapshot` | `TestRegisterSetIsTheMustCheckCollection`、`TestMustCheckSetEqualsOutstandingTasks` |
| 区分销毁与重建 | `ReasonDestroyed` vs `ReasonStale` + epoch | `TestVerdictDistinguishesDestroyThenRecreate`、`TestDeviceLifecycleDestroyAndRecreate` |
| 重建后回调丢弃不补发 | 丢弃只计数留痕、无重放队列 | `TestRecreateDropsStaleCallbackWithoutReplay`、`TestPermStaleCallbackDroppedAfterRecreate` |
| 真实异步链路接入 | perm 排队回调包装器、桥接回包组合 | `TestPermCallbackGuardedOnDestroy`、`TestBridgeReplyCallbackGuardedAfterDestroy`、`TestAsyncWrappedCallbackAfterDestroy` |
| 崩溃机理回归 | 回收视图 panic 模型 + 对照组 | `TestUnguardedCallbackHitsRecycledView` 及各销毁用例 |
