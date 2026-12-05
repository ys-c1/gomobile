# gomobile

移动端能力桥接骨架：权限状态机、请求回包配对、通知排程（免打扰与速率上限）、定位采样过滤。

- `api/` 对外入口，`Options` 是参数声明处
- `internal/perm/` 未知即排队、授权后放行的状态机
- `internal/bridge/` 带超时与乱序容忍的调用器
- `internal/notify/` 免打扰时段与每分钟上限
- `internal/loc/` 间隔 / 位移 / 精度三重过滤
- `internal/deeplink/` 深链解析、登录回跳丢参的故障归类，以及按敏感度切分、带过期的本地暂存（见 `docs/deeplink-stash.md`）
- `cmd/gomobile/` 命令行演示

```
make test
go run ./cmd/gomobile demo
```
