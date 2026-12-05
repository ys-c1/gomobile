# 深链覆盖分类与 70% 阈值策略

升级后第三方 App 注册了同名自定义 scheme，系统会把 `app://...` 链接分发给抢注方，
导致约一半深链打不开。把所有入口一次性换成通用链接（Universal Links / App Links）
可以根治抢注，但每个域名都要部署校验文件（iOS `apple-app-site-association`、
Android `assetlinks.json`），成本随域名数线性上升。

`internal/deeplink` 在解析能力之上提供了一套按域名校验状态分流的治理模型。

## 两类入口

以 `Coverage`（只登记**已确认部署校验文件**的域名）为唯一证据，对每个解析后的
`Link` 调用 `Classify`：

| 分类 | 条件 | 链接形态 | 抢注风险 | 处置 |
| --- | --- | --- | --- | --- |
| `ClassUniversal` | 域名在覆盖表内 | `https://<domain><path>?params`（`Link.UniversalURL`） | 无：系统拉取校验文件确认域名归属 | 不需要降级分支 |
| `ClassSchemeFallback` | 域名不在覆盖表内，且为自定义 scheme | `app://<host><path>?params`（`Link.SchemeURL`） | 有：同名 scheme 可被第三方注册 | 进入可降级集合，保留降级分支 |

可降级入口集合由 `DegradableSet` / `Plan.Degradable` 解出，定义就是
**未覆盖且仍有抢注风险的入口**（`Decision.Degradable = !Covered && HijackRisk`）。
当前深链清单全部是自有自定义 scheme 入口，因此集合大小等于未覆盖入口数。

## 覆盖率阈值决策

入口口径覆盖率：

```
CoverageRate = 已覆盖入口数 / 入口总数
```

`BuildPlan` 默认使用 `DefaultCoverageThreshold = 0.70`（可用
`BuildPlanWithThreshold` 覆盖，非法阈值回落默认值）：

- `CoverageRate >= 0.70`（含恰好 70%）：可降级集合占比 ≤ 30%，规模可维护，
  动作 `ActionMaintainBranches`——只为集合内入口维护自定义 scheme 降级分支。
- `CoverageRate < 0.70`：集合膨胀到不可维护，动作 `ActionAddVerifyFiles`——
  优先为 `Plan.PendingDomains`（未校验去重域名，有序）补部署校验文件，
  `Plan.PendingFiles` 给出每个域名的标准文件路径与 URL；**不新增降级分支**。

阈值作用于入口口径（决定可降级集合大小）；`Plan.DomainRate` 另给域名口径覆盖率，
用于估算校验文件的线性成本。

## 用法

```go
cov := deeplink.NewCoverage("shop.example.com", "help.example.com")
plan, err := deeplink.BuildPlanFromRaw(rawEntries, cov)
if err != nil {
    log.Fatal(err)
}
switch plan.Action {
case deeplink.ActionAddVerifyFiles:
    // 先按 plan.PendingDomains 顺序补校验文件（可按覆盖入口数排优先级）。
case deeplink.ActionMaintainBranches:
    // 只为 plan.Degradable 中的入口保留 app:// 降级分支。
}
```

命令行演示三阶段（现状 50% → 补一个高流量域名到 70% 边界 → 全覆盖）：

```
go run ./cmd/gomobile demo
```

端到端策略回归见 `TestEndToEndCoveragePolicy`。
