# gomobile

移动端能力桥接骨架：权限状态机、请求回包配对、通知排程（免打扰与速率上限）、定位采样过滤。

- `api/` 对外入口，`Options` 是参数声明处
- `internal/perm/` 未知即排队、授权后放行的状态机
- `internal/bridge/` 带超时与乱序容忍的调用器
- `internal/notify/` 免打扰时段与每分钟上限
- `internal/loc/` 间隔 / 位移 / 精度三重过滤
- `internal/deeplink/` 深链解析；`Launcher` 管启动意图：冷热同入口、每次覆盖，
  未完成流程状态按“能否从服务端重建”的白名单边界保留并做目标作用域对账
- `cmd/gomobile/` 命令行演示

```
make test
go run ./cmd/gomobile demo
go run ./cmd/gomobile deeplink   # 冷热启动打开结果对照表（复现热启动旧意图残留）
```

深链启动的关键约定：进程内只建一个 `api.Device`（即一个 `deeplink.Launcher`），
原生层每次收到启动/推送意图（冷启动 Intent、Android `onNewIntent`、iOS
`continueUserActivity`）都必须调用 `Device.Launch(raw, now)`；导航路由只读取
`Launcher.Target()` / `OpenLink()`，不要缓存上一次的深链。
