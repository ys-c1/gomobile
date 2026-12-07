# gomobile

移动端能力桥接骨架：权限状态机、请求回包配对、通知排程（免打扰与速率上限）、定位采样过滤，以及离线资源包的**内容指纹增量下发**（签名清单、跨版本合并、分目录校验、原子切换）。

- `api/` 对外入口，`Options` 是参数声明处
- `internal/perm/` 未知即排队、授权后放行的状态机
- `internal/bridge/` 带超时与乱序容忍的调用器
- `internal/notify/` 免打扰时段与每分钟上限
- `internal/loc/` 间隔 / 位移 / 精度三重过滤
- `internal/deeplink/` 深链解析与回退路径
- `internal/offline/` 离线操作队列/冲突合并；离线资源包指纹清单、增量对账与合并、CAS 存储、分目录校验、原子升级
- `cmd/gomobile/` 命令行演示
- `cmd/offlinebench/` 200MiB 三版本增量证据基准（体积 6× 差与首启耗时）

```
make test
go run ./cmd/gomobile demo
make bench        # 生成确定性 200MiB 资源树，实测整包 vs 指纹增量，产物在 artifacts/
```

## 离线资源包：内容指纹增量下发

旧做法按版本整包重下（200MiB 资源吃光流量）。新做法每个资源登记
`(path, size, sha256)` 并写入 Ed25519 签名清单，升级时以本机当前清单与
目标签名清单做指纹差，只拉缺失内容块：

- **资源集合圈定**：`offline.DefaultPolicy` / `ScanScope` 按目录与类型圈定必须增量的资源；
  控制面（清单/签名/指针）单独直发。
- **跨版本只下一次**：`BuildDelta(local, target)` 直接对任意旧版本求累计差；
  `MergeDeltas` 可把链式增量按路径最终态折叠合并（跳两个版本也只拉一次最终块集）。
- **离线可校验、失败不换包**：清单/增量清单用钉扎公钥离线验签；块落 CAS 临时文件，
  长度+SHA-256 双校验通过才入库；暂存包全部分目录校验通过后才原子替换 `state.json`，
  下载截断/篡改/缺块/坏签名时旧包继续服务（见 `TestUpdaterFailuresKeepOldPackage`）。
- **分目录隔离**：每个目录有独立根哈希与 `DirResult`；运行期 `DirResolver` 对损坏目录
  逐目录回退上一好版本，坏一个页面目录不影响其他资源。
- **证据**：`make bench` 实测 v1→v2 整包 200.23MiB vs 增量 33.31MiB（**6.01×**），
  v1→v3 跳级 39.47MiB 且恰好 79 次块请求；首启关键目录懒校验中位 ~1ms。
  报告见 `artifacts/offline-delta-report.md`，原始指标见 `artifacts/bench-result.json`。

接入真实 HTTP 发布时只需实现 `offline.BlobFetcher`（按 `sha256` 拉块）并把发布公钥
钉扎进 `offline.Updater.Pub`，编排与校验逻辑不变。
