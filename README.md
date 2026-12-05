# gomobile

移动端能力桥接骨架：权限状态机、请求回包配对、通知排程（免打扰与速率上限）、定位采样过滤。

- `api/` 对外入口，`Options` 是参数声明处
- `internal/perm/` 未知即排队、授权后放行的状态机
- `internal/bridge/` 带超时与乱序容忍的调用器
- `internal/notify/` 免打扰时段与每分钟上限
- `internal/loc/` 间隔 / 位移 / 精度三重过滤
- `internal/loccold/` 冷启动定位缓存的年龄裁决与「年龄上界↔首屏耗时↔误差」区间反解
- `cmd/gomobile/` 命令行演示
- `cmd/loccoldexp/` 缓存年龄权衡实验运行器，数据写到 `artifacts/data/`
- `analysis/plot.py` 由实验数据出图到 `artifacts/charts/`，分析报告见 `artifacts/report.md`

```
make test
go run ./cmd/gomobile demo
make exp charts   # 重跑冷启动定位缓存分析并出图
```
