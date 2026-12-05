# 深链回跳丢参：暂存与隐私留存设计

## 1. 故障树

用户点开深链后停在登录页，归到三条互斥分支（见 `diagnose.go` 的 `Diagnose`）：

| 分支 | 触发条件 | 枚举 |
| --- | --- | --- |
| 未登录 | 白名单内路径，但当前无登录态 | `LandingNotLogin` |
| 白名单外 | 目标路径不在公开白名单，且当前无登录态 | `LandingOutsideWhitelist` |
| 登录后丢参数 | 登录回跳只带首页地址，原始深链参数丢失 | `LandingParamLost` |

判定顺序上，回跳丢参独立成支且优先判定——它与登录态无关，只要回跳只给首页地址就算这一支，
避免被“未登录/白名单外”掩盖。

## 2. 投诉统计

最近 20 次投诉的归类（`Tally` 复现）：

- 回跳丢参 10 次，占 50%；
- 未登录 5 次；
- 白名单外 5 次。

根因在 `Fallback`：回退地址只拼了 `scheme+host+path`，查询参数整体丢弃。
占比一半的故障靠“补登录态/扩白名单”都治不了，必须把原始深链在本地暂存、回跳后取回。

## 3. 为什么不能整条暂存

深链查询参数里常带手机号（`phone`）、地址（`addr`）、定位（`lat/lon`）。
整条深链长期落盘 = 隐私数据长期留存，踩隐私红线。因此先按敏感度切分，再分别设过期。

切分规则（`classify.go`）：

- 参数名命中敏感词（`phone/mobile/tel/addr/location/lat/lon/...`，小写子串匹配）；
- 或参数值本身是手机号（`1[3-9]xxxxxxxxx`，容忍空格与连字符）。

命中任一即 `Sensitive`，其余为 `Insensitive`。

## 4. 留存区间反解

设敏感暂存的过期时间为 TTL，它必须同时满足两个约束（`retention.go`）：

```
MinRetention <= TTL <= PrivacyMax
```

- 下界 `MinRetention`（最短留存要求）：登录回跳要走完整个授权流程，TTL 短于它，
  用户回到 App 前暂存就过期，救不回深链。
- 上界 `PrivacyMax`（隐私要求）：含手机号、地址的敏感数据本地留存不得超过它。

可行区间为 `[MinRetention, PrivacyMax]`：

- 区间非空（`MinRetention <= PrivacyMax`）：敏感 TTL 取上界 `PrivacyMax`，
  在隐私红线内给回跳留足窗口；不敏感部分只取 `MinRetention`，不无谓长存。
- 区间为空（`MinRetention > PrivacyMax`，两界交叉）：敏感参数**不落盘**，
  只暂存路径与不敏感参数，敏感键记入 `Entry.RefetchKeys`，回跳后由业务侧重新拉取，
  再经 `Store.Restore` 重组。

## 5. 暂存与取回流程（`store.go`）

```
Parse(raw)
  └─ Store.Stash(link, now)
       ├─ Classifier.Split → Insensitive / Sensitive
       ├─ plainExpireAt   = now + MinRetention
       └─ 可行？ Sensitive 落盘，sensitiveExpireAt = now + PrivacyMax
               否：Sensitive 丢弃，键名入 RefetchKeys
登录回跳（只带首页地址 + 暂存 ID）
  └─ Store.Take(id, now)
       ├─ 整条过期 → 取不到
       ├─ 敏感字段先过隐私上界 → Sensitive 作废、转 RefetchKeys，普通部分仍可回跳
       └─ 一次性取回（暂存只服务紧接着的一次回跳）
  └─ Store.Restore(entry, refetch)
       ├─ RefetchKeys 未补齐 → 报错并列出缺失键
       ├─ refetch 含未声明键 → 拒绝（防注入无关参数）
       └─ 合并 Insensitive + Sensitive + refetch，重算 Fallback
```

`Store` 是内存实现并自带 `GC`；落地端替换为加密本地存储即可，接口不变。
敏感与不敏感字段分表、分别计过期，是隐私要求能独立于回跳窗口生效的前提。

## 6. 文件

- `classify.go`：敏感度分级与切分。
- `retention.go`：留存约束、可行区间判定、TTL 求解。
- `store.go`：分字段暂存、过期、取回、回跳重组与 GC。
- `diagnose.go`：故障树三分支归类与投诉统计。
- `deeplink.go`：原有解析 / 回退 / 合并，未改动。
