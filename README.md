# gomobile

移动端能力桥接骨架：权限状态机、请求回包配对、通知排程（免打扰与速率上限）、定位采样过滤、备忘字段级离线合并。

- `api/` 对外入口，`Options` 是参数声明处
- `internal/perm/` 未知即排队、授权后放行的状态机
- `internal/bridge/` 带超时与乱序容忍的调用器
- `internal/notify/` 免打扰时段与每分钟上限
- `internal/loc/` 间隔 / 位移 / 精度三重过滤
- `internal/offline/` 备忘的**字段级合并**：按优先级逐字段裁决、来源追溯、审计记录、冲突待裁决
  - `memo.go` 备忘字段模型（6 字段，每个字段自带值/来源设备/修改时间）
  - `priority.go` 合并优先级 `P0 用户裁决 > P1 单边修改 > P2 同向修改 > P3 时间兜底(待裁决) > P4 基线`
  - `engine.go` 合并引擎与用户裁决入口 `Solve`
  - `journal.go` 字段级审计簿（谁、何时、按什么规则、覆盖了谁）
  - `replay/` 18 场景可回放数据集，并排对照整条 LWW 与字段级合并
- `cmd/gomobile/` 命令行演示
- `cmd/merge-report/` 合并复核报告（终端表格 + 可选 JSON）

```
make test
go run ./cmd/gomobile demo
go run ./cmd/merge-report -json artifacts/merge-report.json
```

## 为什么必须字段级合并

`replay` 数据集把 18 个"两台设备同改一条备忘"的场景摊开（每场景 6 字段，共 108 个字段槽）：

| 策略 | 行为 | 误覆盖 | 真冲突 |
| --- | --- | --- | --- |
| 按时间（整条 LWW，旧 `offline.Merge`） | 整条取时间较晚者 | **36 槽 / 108 = 33.33%（三成三）** | 不提示，静默吞掉 |
| 按字段（`offline.Engine`） | 逐字段按 P0-P4 裁决 | **0 槽**（36 个单边修改全保留） | **9 条**，挂起等用户在页面选择 |

冲突只在"两台把同一字段改成不同值"时产生（S16/S17 各 4 条 + S18 1 条 = 9 条）；
单边修改走 P1 直接保留，同向修改走 P2 合并署名，都不打扰用户。

