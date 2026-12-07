// Package caps 做桥接方法的能力协商：调用前查原生能力位，不支持即走降级，杜绝白屏。
package caps

import "sort"

// Entry 描述一个桥接方法的协商属性。
type Entry struct {
	Method    string
	Gen       int    // 首次出现的原生代次
	Negotiate bool   // 调用前是否必须先协商
	Fallback  string // 降级路径说明
}

// 方法目录。
// Gen1：初代原生层基线方法，所有在售原生层都具备，免协商；
// Gen2：后续模块新增方法，上桥前必须协商。
// 未登记方法一律按“必须协商”处理（fail-closed），新方法不可能被无条件调用。
var catalog = map[string]Entry{
	// ---- Gen1 基线（initial import：perm/bridge/notify/loc）----
	"vibrate":         {Method: "vibrate", Gen: 1, Negotiate: false},
	"perm.request":    {Method: "perm.request", Gen: 1, Negotiate: false},
	"notify.schedule": {Method: "notify.schedule", Gen: 1, Negotiate: false},
	"loc.report":      {Method: "loc.report", Gen: 1, Negotiate: false},

	// ---- Gen2 新增（deeplink/offline 已落地，其余随模块接入补登记）----
	"deeplink.parse":    {Method: "deeplink.parse", Gen: 2, Negotiate: true, Fallback: "本地 deeplink.Parse 解析，失败给 https 回退地址"},
	"offline.enqueue":   {Method: "offline.enqueue", Gen: 2, Negotiate: true, Fallback: "本地 offline.Queue 内存队列，联网后回灌"},
	"offline.drain":     {Method: "offline.drain", Gen: 2, Negotiate: true, Fallback: "本地 offline.Queue 出队"},
	"offline.merge":     {Method: "offline.merge", Gen: 2, Negotiate: true, Fallback: "本地 offline.Merge 冲突合并"},
	"audit.report":      {Method: "audit.report", Gen: 2, Negotiate: true, Fallback: "本地 WAL 缓冲，批量补报"},
	"graph.query":       {Method: "graph.query", Gen: 2, Negotiate: true, Fallback: "返回降级子图/空结果并打 degraded 标"},
	"ssr.render":        {Method: "ssr.render", Gen: 2, Negotiate: true, Fallback: "退回 H5 URL，由客户端渲染"},
	"dataversion.check": {Method: "dataversion.check", Gen: 2, Negotiate: true, Fallback: "按当前版本放行并延后重试"},
	"backfill.run":      {Method: "backfill.run", Gen: 2, Negotiate: true, Fallback: "跳过本次并调度重试"},
}

// Lookup 返回目录项；未登记方法 ok=false。
func Lookup(method string) (Entry, bool) {
	e, ok := catalog[method]
	return e, ok
}

// IsLegacy 报告是否为初代基线方法（免协商）。
func IsLegacy(method string) bool {
	e, ok := catalog[method]
	return ok && !e.Negotiate
}

// Catalog 返回按方法名排序的目录副本，供探针与文档使用。
func Catalog() []Entry {
	out := make([]Entry, 0, len(catalog))
	for _, e := range catalog {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Method < out[j].Method })
	return out
}
