# gomobile

移动端能力桥接骨架：权限状态机、请求回包配对、通知排程（免打扰与速率上限）、定位采样过滤、深链截断标定与带过期短链。

- `api/` 对外入口，`Options` 是参数声明处
- `internal/perm/` 未知即排队、授权后放行的状态机
- `internal/bridge/` 带超时与乱序容忍的调用器
- `internal/notify/` 免打扰时段与每分钟上限
- `internal/loc/` 间隔 / 位移 / 精度三重过滤
- `internal/deeplink/` 深链解析、参数丢失三候选诊断、截断概率标定与外置区间决策
- `internal/shortlink/` 超长参数外置换短链，强制 TTL，到期不可解析
- `cmd/gomobile/` 命令行演示

```
make test
go run ./cmd/gomobile demo
```

## 深链长参数为什么丢一半

三个候选逐个排查（`Diagnose`）：

| 候选 | 特征 | 结论 |
|---|---|---|
| 系统截断 | 落地链是原始链的严格前缀，长度变短，后半段整段消失 | **成立** |
| 编码丢失 | 长度不变，字节被改写（残缺百分号转义、替换字符） | 排除 |
| 解析丢弃 | 原始串完整到达，解析后部分参数键缺失 | 排除 |

系统在 Intent/URI 传递环节按固定字节位截断。单台设备截断点固定（重复试验切点不变），
机型群体内截断点均匀分布于 2048–4096 字节，因此截断概率分段线性：

- 长度 ≤ 2048 B：概率 0（可靠长度，内联安全）
- 2048–4096 B：概率随长度线性上升
- 长度 ≥ 4096 B：概率 1

蒙特卡洛标定（每台设备一个固定截断点）与理论曲线的偏差只来自有限采样。

## 反解外置参数体量区间

```
体量 ≤ 2048 B                内联在深链里
2049 B – 16 KiB（16384 B）   必须外置，置换短链
> 16 KiB                     短链也装不下，拒绝生成
```

- 下界 = 可靠长度 2048 B（截断概率为 0 的最大长度）
- 上界 = 短链服务容量 16 KiB
- 外置后的短链本身只有二十几字节，远在可靠长度内

## 短链必须能过期

`internal/shortlink` 对每条短链强制 TTL（默认 72 小时，上限 30 天）：

- 到期或不存在的短码，解析与定时清扫两条路径都返回同一错误，不区分存量，到期记录被删除
- 旧链接到期后永久不可还原，不会出现历史链接永久可解析
- `Store` 是接口，内存实现仅供演示与测试，生产可换 Redis（天然支持 key TTL）

## 标定命令

```
go run ./cmd/gomobile measure                 # 输出长度-概率表，生成 HTML 报告与 CSV
go run ./cmd/gomobile measure -devices 8000   # 更多模拟设备，采样误差更小
go run ./cmd/gomobile externalize -kb 4       # 4 KiB 参数外置并演示到期失效
go run ./cmd/gomobile externalize -kb 1       # 可靠长度内，直接内联
go run ./cmd/gomobile externalize -kb 20      # 超容量，拒绝生成
```

报告写到 `artifacts/deeplink-truncation-report.html`，自包含无外部依赖，
含理论/实测双曲线、十字线 tooltip、键盘导航、表格视图与明暗双主题。
