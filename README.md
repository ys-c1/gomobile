# gomobile

移动端能力桥接骨架：权限状态机、请求回包配对、通知排程（免打扰与速率上限）、定位采样过滤，
以及按请求号配对与号段回收窗口。

- `api/` 对外入口，`Options` 是参数声明处
- `internal/perm/` 未知即排队、授权后放行的状态机
- `internal/bridge/` 按请求号配对、带定长号段与回收窗口的调用器
- `internal/notify/` 免打扰时段与每分钟上限
- `internal/loc/` 间隔 / 位移 / 精度三重过滤
- `cmd/gomobile/` 命令行演示（`demo` 全能力、`bridge` 配对与回收窗口）

```
make test
go run ./cmd/gomobile demo
go run ./cmd/gomobile bridge
```

## 回包配对与号段回收窗口（internal/bridge）

原先假设回包一定按请求顺序到达，并发三个请求时实测出现响应错配，甲的结果给了乙。
反例说明顺序假设不成立：通道只保证送达，不保证次序。改为按请求号配对后错配占比
从两成降到零，但号段回收又成了新问题。可以证明回收过早会让迟到的回包无处可去
（落到重发后的新请求上，错配再现），回收过晚会让号段在高峰被耗尽，两个方向互相
拉扯。据此可反解出回收窗口的可行区间：**下界由最大往返时延差决定，上界由号段容量
除以峰值速率决定**。

### 1. 顺序假设不成立 → 按号配对

`PairByOrder(issued, arrived)` 就是顺序假设的写法：第 `i` 个回包配给第 `i` 个请求。
三个请求的回包按 `2,1,0` 到达时，首尾各错一条，错配占比 `2/3`（代码里用逆序
`PairByOrder` 实测，`TestOrderPairingMismatchesUnderReordering`）。

`PairByNumber(issued, arrived)` 只按回包自带的请求号配对：号等于哪次请求就配给哪次，
与到达次序无关。同一乱序下错配为零、孤儿为零。找不到在途请求的号计入孤儿
（迟到的回包在号段被回收后即落在这里），**绝不改配给别的请求**。

`Caller` 端到端同样按号：`Deliver` 查的是 `pending[reply.ID]`，不是“下一个等待者”。
`TestCallerMatchesByNumberUnderConcurrency` 用三个并发请求、逆序投递回包，逐个核对
每个请求拿到的载荷就是自己的号。

### 2. 回收过早 → 迟到的回包落到新请求上

号段回收后同一个号会被重发。若窗口为零（`NewSegment(1, 0)`），`m0` 结算后立刻被
下一次请求取走，此时原先 `m0` 的回包迟到到达，按号恰好配给新请求，错配再现
（`TestEarlyRecycleMismatches`、`go run ./cmd/gomobile bridge` 的第一段）。

窗口内的旧号则不会重发：旧回包在号段里找不到在途占位，`Deliver` 返回 false，回包
被丢弃（`TestLateReplyDroppedInsideWindow`）。这就是“无处可去”的反面——回收窗口足够
长，迟到的回包只会被丢弃，不会张冠李戴。

### 3. 回收过晚 → 号段在高峰被耗尽

号在回收窗口内一直被占住，容量有限。`NewSegment(4, 10s)` 连续取四个号后，第五次取号
返回 `model.ErrExhausted`（`TestSegmentExhaustionDuringWindow`）；窗口到期后已结算的号
才能重发。`Caller.BeginE` 把耗尽错误直接返回，`Device.Call` 不等待超时
（`TestBridgeSegmentExhausted`）。

### 4. 可行区间的两个界

记号段容量 `C`、峰值请求速率 `r`（个/秒）、最短与最长往返时延 `RTMin`、`RTMax`，
回收窗口 `W`：

```
下界：W ≥ RTMax − RTMin      （最大往返时延差）
上界：W ≤ C / r              （号段容量除以峰值速率）
```

- **下界**：同一批请求里最快完成的先结算、最慢的还在路上，两者到达时刻最多相差
  `RTMax − RTMin`。号若在此之前回收重发，迟到的回包就会落到新请求上（第 2 节）。
- **上界**：窗口内每个号都被占住，峰值下一秒钟约有 `r` 个号在窗口里，占用数约
  `W·r`；号段只有 `C` 个号，故须 `W·r ≤ C`。

`Window{Capacity, PeakRate, RTMin, RTMax}` 的 `Lower()` / `Upper()` / `Feasible()` /
`Clamp()` 直接给出两个界与区间取点。样例 `C=2048, r=200, RTMin=15ms, RTMax=65ms`：
下界 `50ms`、上界 `10.24s`、区间非空。若 `C=8, r=1000, RTMin=1ms, RTMax=90ms`：
下界 `89ms` 超过上界 `8ms`，`Feasible()` 为 false，此时只能降速率、加容量或收紧时延差。

| 配置 | 下界 RTMax−RTMin | 上界 C/r | 区间 |
| --- | ---: | ---: | --- |
| C=2048, r=200, 15→65ms | 50ms | 10.24s | 非空 |
| C=1024, r=100, 20→120ms | 100ms | 10.24s | 非空 |
| C=8, r=1000, 1→90ms | 89ms | 8ms | 空 |

`api.Options` 暴露 `BridgeCapacity`（默认 1024，0 表示不设上限、号永不回收）与
`BridgeWindowMS`（默认 200）。超时结算的号同样进入回收窗口
（`TestBridgeTimeoutRecyclesAfterWindow`）。

### 5. 对应验证

| 结论 | 实现 | 测试 |
| --- | --- | --- |
| 顺序假设不成立 | `PairByOrder` + 乱序反例 | `TestOrderPairingMismatchesUnderReordering` |
| 按号配对零错配 | `PairByNumber`、`Caller.Deliver` | `TestPairByOrderAllPermutations`、`TestCallerMatchesByNumberUnderConcurrency`、`TestConcurrentCallsMatchByNumber` |
| 回收过早 → 迟到回包落到新请求 | `Segment` 零窗口重发 | `TestEarlyRecycleMismatches`、`TestRecycleWindowEndToEnd` |
| 回收过晚 → 号段耗尽 | `Segment.pick` 无空号返回 `ErrExhausted` | `TestSegmentExhaustionDuringWindow`、`TestBridgeSegmentExhausted` |
| 下界 = 最大往返时延差 | `Window.Lower` | `TestWindowLowerIsRTTSpread`、`TestWindowCoversObservedRTTSpread` |
| 上界 = 容量除以峰值速率 | `Window.Upper` | `TestWindowUpperIsCapacityOverRate`、`TestWindowIntervalBoundary` |
| 两个界可达、可反解 | `Window.Feasible` / `Clamp` | `TestWindowFeasibleAndEmpty`、`TestWindowFeasibility` |
