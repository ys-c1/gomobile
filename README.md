# gomobile

移动端能力桥接骨架：权限状态机、请求回包配对、通知排程（免打扰与速率上限）、定位采样过滤、深链解析与保真回退链。

- `api/` 对外入口，`Options` 是参数声明处
- `internal/perm/` 未知即排队、授权后放行的状态机
- `internal/bridge/` 带超时与乱序容忍的调用器
- `internal/notify/` 免打扰时段与每分钟上限
- `internal/loc/` 间隔 / 位移 / 精度三重过滤
- `internal/deeplink/` 深链解析、同构路由表与三层回退链
- `cmd/gomobile/` 命令行演示

```
make test
go run ./cmd/gomobile demo
```

## 深链回退链

回退地址不能写成首页：推送一条商品链接，App 未装时若回退首页，用户永远到不了那件商品。
同路径回退相对首页回退的到达占比高出约五成，因此**回退保真度等于路径一致率**——
App 的每个目标路径都要在网页侧维护同构路由表（`RouteTable`），网页层只承接表内同路径路由；
表外路径不伪造地址、不回首页，直接进入商店层。

回退优先级是一个有序集合，集合大小等于当前链接可回退的载体数，三层按可用性排序：

1. **应用**（`CarrierApp`）：原始深链原样唤起 App 目标页，路径零损耗；
2. **网页**（`CarrierWeb`）：路由表命中时用 `https://<web-origin><同路径>` 承接，保留查询参数；
3. **商店**（`CarrierStore`）：配置了商店地址（App Store / 应用市场）时的安装兜底。

```go
l, _ := deeplink.Parse("app://shop/item/42?from=push")
b, _ := deeplink.NewChainBuilder(deeplink.ChainConfig{
    WebOrigin: "https://shop.example.com",
    Routes:    map[string]string{"/item/42": ""}, // value 留空 = 与 App 同路径
    StoreURL:  "https://apps.apple.com/cn/app/id123456789",
})
chain := b.Build(l)                 // [app, web, store]；路由未命中时网页层自动缺席
chain.Len()                        // 可回退载体数 = 优先级集合大小
b.RouteTable().ConsistencyRate(...) // 路径一致率 = 回退保真度
```

旧的包级 `deeplink.Fallback(scheme, host, path)` 仍返回不依赖路由表的同路径网页候选地址
（如 `app://shop/item/42` → `https://shop/item/42`），既有行为保持不变。
