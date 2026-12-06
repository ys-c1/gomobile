package sensor

import (
	"encoding/json"
	"fmt"
	"html"
	"math"
	"strconv"
	"strings"
)

// RenderHTML 生成自包含的单文件报告（内联 SVG + 原生 JS，无外部依赖）。
func RenderHTML(a *Analysis) string {
	var b strings.Builder
	b.WriteString(htmlHead(a))
	b.WriteString(`<body>
<div class="viz-root">
  <header class="page-head">
    <div>
      <h1>传感器采样频率治理：可用区间核对与两版并排对比</h1>
      <p class="sub">固定最高频 vs 场景+电量自适应 · 确定性仿真 · 数据由 <code>internal/sensor</code> 计算</p>
    </div>
    <div class="head-actions">
      <span class="meta">种子 ` + strconv.FormatInt(a.Seed, 10) + ` · ` + a.GeneratedAt.Format("2006-01-02 15:04 MST") + `</span>
      <button id="theme-toggle" type="button" aria-label="切换明暗主题">🌓 主题</button>
    </div>
  </header>

  <section class="tiles" aria-label="核心结论">
    <div class="tile tile-fixed"><div class="tile-label">固定版 · 页面停留 1h 掉电</div><div class="tile-value">` + f2(a.Page.Fixed.DrainPct) + `%</div><div class="tile-note">100Hz 写死 · 现场锚点 30%</div></div>
    <div class="tile tile-adapt"><div class="tile-label">自适应版 · 同一小时掉电</div><div class="tile-value">` + f2(a.Page.Adaptive.DrainPct) + `%</div><div class="tile-note">场景选频 + 电量分档 + 防抖</div></div>
    <div class="tile tile-ratio"><div class="tile-label">耗电倍数（固定 / 自适应）</div><div class="tile-value">` + f2(a.Page.DrainRatio) + `×</div><div class="tile-note">两版能耗 ` + comma(a.Page.Fixed.EnergyMJ) + ` / ` + comma(a.Page.Adaptive.EnergyMJ) + ` mJ</div></div>
    <div class="tile tile-band"><div class="tile-label">达标区间下端 ` + f1(a.Interval.LowHz) + `Hz 完整率</div><div class="tile-value">` + pct1(a.Interval.LowRow.Completeness*100) + `</div><div class="tile-note">门槛 95% · 该端掉电 ` + pct2(a.Interval.LowRow.DrainPctPerHour) + `/时</div></div>
  </section>

  <section class="card">
    <div class="card-head"><h2>图 1 · 频率扫描：数据完整率（小倍数之一）</h2><span class="card-hint">悬停节点看明细 · 阴影为数据驱动达标区间</span></div>
    <div class="chart-wrap">` + sweepCompletenessSVG(a) + `</div>
    <p class="note">完整率为对采样网格相位取期望的特征命中比例：宽度 w 的特征在间隔 δ=1000/hz 下命中概率 min(1, w/δ)，曲线对频率单调。` +
		fmt.Sprintf(" %.0fHz 首次达到 %.0f%%（实测 %s），%.0fHz 达到 100%% 饱和；95%% 插值交点约 %.1fHz。",
			a.Interval.LowHz, a.Interval.Target*100, pct1(a.Interval.LowRow.Completeness*100),
			a.Interval.HighHz, a.Interval.CrossHzInterpol) + `</p>
  </section>

  <section class="card">
    <div class="card-head"><h2>图 2 · 频率扫描：每小时耗电（小倍数之二，独立纵轴）</h2><span class="card-hint">单位：占 4000mAh 参考电池的掉电百分比/小时</span></div>
    <div class="chart-wrap">` + sweepEnergySVG(a) + `</div>
    <p class="note">耗电模型 P(hz)=` + f0(a.Profile.BaseMW) + ` + ` + f2(a.Profile.SampleMJ) + `×hz mW，最高频端点按现场 30%/h 锚点标定。` +
		fmt.Sprintf(" 区间两端 %gHz→%gHz 耗电差 %s mJ（+%s pp/时，%.2f×）；全范围 1→100Hz 为 %.2f×。",
			a.Interval.Band.Low.Hz, a.Interval.Band.High.Hz, comma(a.Interval.Band.EnergyDeltaMJ),
			f2(a.Interval.Band.DrainDeltaPct), a.Interval.Band.EnergyRatio, a.Interval.Outer.EnergyRatio) + `</p>
  </section>

  <section class="card">
    <div class="card-head"><h2>图 3 · 一小时页面停留：电量轨迹并排</h2>
      <div class="legend"><span class="lg"><i class="sw sw-fixed"></i>固定 100Hz</span><span class="lg"><i class="sw sw-adapt"></i>场景+电量自适应</span></div>
    </div>
    <div class="chart-wrap">` + trajectorySVG("page", a.Page) + `</div>
    <p class="note">同一 3600s 场景时间线（5 段 28s 交互）。自适应版平均 ` + f2(a.Page.Adaptive.TimeAvgHz) + `Hz、切换 ` +
		strconv.Itoa(a.Page.Adaptive.SwitchCount) + ` 次；结束电量 ` + pct2(a.Page.Adaptive.EndBatteryPct) + ` vs 固定 ` + pct2(a.Page.Fixed.EndBatteryPct) + `。</p>
  </section>

  <section class="card">
    <div class="card-head"><h2>图 4 · 低电量 15% 起步：兜底分档的效果</h2>
      <div class="legend"><span class="lg"><i class="sw sw-fixed"></i>固定 100Hz</span><span class="lg"><i class="sw sw-adapt"></i>自适应（临界直降 1Hz）</span></div>
    </div>
    <div class="chart-wrap">` + trajectorySVG("low", a.Low) + `</div>
    <p class="note">固定版约 30 分钟耗尽（第 ` + strconv.Itoa(a.Low.Fixed.EmptyAtSec) + ` 秒）；自适应版在电量跌破 10% 时绕过防抖直降 ` +
		f1(a.Profile.MinHz) + `Hz，一小时后仍剩 ` + pct2(a.Low.Adaptive.EndBatteryPct) + `。续航长测（6h 上限）：固定 ` +
		strconv.Itoa(a.Endurance.FixedEmptyAtSec) + `s 耗尽，自适应 ` + enduranceAdaptiveText(a.Endurance) + `，多撑 ` + gainText(a.Endurance) + `。</p>
  </section>

  <section class="card">
    <div class="card-head"><h2>表 1 · 扫描全量数据（区间核对依据）</h2></div>
    <div class="table-wrap">` + sweepTable(a) + `</div>
  </section>

  <section class="card">
    <div class="card-head"><h2>表 2 · 传感器 × 电量档策略矩阵（子类覆盖 / 曲线差异）</h2><span class="card-hint">活跃交互场景 · 80/35/15/5% 代表四档</span></div>
    <div class="table-wrap">` + matrixTable(a) + `</div>
  </section>

  <section class="card">
    <div class="card-head"><h2>表 3 · 防抖压力测试与自适应切换明细</h2></div>
    <div class="two-col">
      <div>` + flapTable(a) + `</div>
      <div>` + eventTable(a) + `</div>
    </div>
  </section>

  <footer class="page-foot">
    <p>复现：<code>make test</code>（全部断言）或 <code>go run ./cmd/sensorbench</code>（重新生成 artifacts/sensor-frequency.{json,md,html}）。</p>
    <p>本图为工程仿真核对：能耗系数为显式模型参数并以现场锚点标定，用于频率区间与相对耗电的可复算证明；非芯片 datasheet 实测。</p>
  </footer>
</div>
<div id="tip" class="viz-tip" hidden></div>
` + jsBlock(a) + `
</body></html>`)
	return b.String()
}

func f0(x float64) string { return strconv.FormatFloat(x, 'f', 0, 64) }

func htmlHead(a *Analysis) string {
	return `<!doctype html>
<html lang="zh-CN" data-theme="">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>传感器采样频率治理 · 区间核对与两版对比</title>
<style>
:root{color-scheme:light;
  --surface:#fcfcfb;--page:#f9f9f7;--ink:#0b0b0b;--ink-2:#52514e;--muted:#898781;--grid:#e1e0d9;--axis:#c3c2b7;
  --series-1:#2a78d6;--series-2:#eb6834;--series-3:#1baf7a;--band:rgba(42,120,214,.10);--band-line:rgba(42,120,214,.55);
  --border:rgba(11,11,11,.10);--tip-bg:#1c1c1b;--tip-ink:#f0efec;}
@media (prefers-color-scheme: dark){
  :root:not([data-theme="light"]){color-scheme:dark;
    --surface:#1a1a19;--page:#0d0d0d;--ink:#f0efec;--ink-2:#c3c2b7;--muted:#898781;
    --grid:#2c2c2a;--axis:#383835;--series-1:#3987e5;--series-2:#d95926;--series-3:#199e70;
    --band:rgba(57,135,229,.16);--band-line:rgba(57,135,229,.6);--border:rgba(255,255,255,.10);--tip-bg:#f0efec;--tip-ink:#1a1a19;}
}
:root[data-theme="dark"]{color-scheme:dark;
  --surface:#1a1a19;--page:#0d0d0d;--ink:#f0efec;--ink-2:#c3c2b7;--muted:#898781;
  --grid:#2c2c2a;--axis:#383835;--series-1:#3987e5;--series-2:#d95926;--series-3:#199e70;
  --band:rgba(57,135,229,.16);--band-line:rgba(57,135,229,.6);--border:rgba(255,255,255,.10);--tip-bg:#f0efec;--tip-ink:#1a1a19;}
:root[data-theme="light"]{color-scheme:light;
  --surface:#fcfcfb;--page:#f9f9f7;--ink:#0b0b0b;--ink-2:#52514e;--muted:#898781;
  --grid:#e1e0d9;--axis:#c3c2b7;--series-1:#2a78d6;--series-2:#eb6834;--series-3:#1baf7a;
  --band:rgba(42,120,214,.10);--band-line:rgba(42,120,214,.55);--border:rgba(11,11,11,.10);--tip-bg:#1c1c1b;--tip-ink:#f0efec;}
*{box-sizing:border-box}
html,body{margin:0;padding:0}
body{background:var(--page);color:var(--ink);font-family:system-ui,-apple-system,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif;}
.viz-root{max-width:1120px;margin:0 auto;padding:28px 20px 56px;}
.page-head{display:flex;justify-content:space-between;gap:16px;align-items:flex-start;margin-bottom:20px;flex-wrap:wrap}
h1{font-size:24px;line-height:1.3;margin:0 0 6px;letter-spacing:-.01em}
.sub{margin:0;color:var(--ink-2);font-size:13.5px}
code{font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;font-size:.92em;background:var(--grid);padding:1px 5px;border-radius:5px}
.head-actions{display:flex;flex-direction:column;align-items:flex-end;gap:8px}
.meta{font-size:12px;color:var(--muted);font-variant-numeric:tabular-nums}
#theme-toggle{border:1px solid var(--border);background:var(--surface);color:var(--ink);border-radius:8px;padding:6px 12px;font-size:13px;cursor:pointer}
#theme-toggle:hover{border-color:var(--axis)}
.tiles{display:grid;grid-template-columns:repeat(4,1fr);gap:12px;margin-bottom:18px}
.tile{background:var(--surface);border:1px solid var(--border);border-radius:12px;padding:14px 16px}
.tile-label{font-size:12.5px;color:var(--ink-2);margin-bottom:6px}
.tile-value{font-size:30px;font-weight:700;letter-spacing:-.02em;font-variant-numeric:tabular-nums;line-height:1.1}
.tile-note{font-size:11.5px;color:var(--muted);margin-top:6px;line-height:1.4}
.tile-fixed .tile-value{color:var(--series-2)} .tile-adapt .tile-value{color:var(--series-3)} .tile-ratio .tile-value{color:var(--series-1)}
.card{background:var(--surface);border:1px solid var(--border);border-radius:14px;padding:18px 20px 14px;margin-bottom:16px}
.card-head{display:flex;justify-content:space-between;align-items:baseline;gap:12px;flex-wrap:wrap;margin-bottom:6px}
.card h2{font-size:16.5px;margin:0;letter-spacing:-.01em}
.card-hint{font-size:12px;color:var(--muted)}
.chart-wrap{width:100%;overflow-x:auto}
svg.chart{width:100%;height:auto;display:block;min-width:640px}
.note{font-size:12.5px;color:var(--ink-2);line-height:1.65;margin:8px 2px 2px}
.legend{display:flex;gap:16px;font-size:12.5px;color:var(--ink-2)}
.lg{display:inline-flex;align-items:center;gap:6px;white-space:nowrap}
.sw{width:16px;height:4px;border-radius:2px;display:inline-block}
.sw-fixed{background:var(--series-2)} .sw-adapt{background:var(--series-3)}
.axis-text{fill:var(--muted);font-size:11px;font-variant-numeric:tabular-nums}
.axis-line{stroke:var(--axis);stroke-width:1}
.grid-line{stroke:var(--grid);stroke-width:1}
.threshold-line{stroke:var(--muted);stroke-width:1.4;stroke-dasharray:6 4}
.threshold-text{fill:var(--muted);font-size:11.5px}
.band-rect{fill:var(--band)}
.band-edge{stroke:var(--band-line);stroke-width:1.2;stroke-dasharray:4 3}
.band-label{fill:var(--series-1);font-size:12px;font-weight:600}
.line-comp{fill:none;stroke:var(--series-1);stroke-width:2.5;stroke-linejoin:round;stroke-linecap:round}
.line-fixed{fill:none;stroke:var(--series-2);stroke-width:2.5;stroke-linejoin:round;stroke-linecap:round}
.line-adapt{fill:none;stroke:var(--series-3);stroke-width:2.5;stroke-linejoin:round;stroke-linecap:round}
.dot-comp{fill:var(--surface);stroke:var(--series-1);stroke-width:2}
.dot-key{fill:var(--series-1);stroke:var(--surface);stroke-width:2}
.dot-fixed{fill:var(--series-2);stroke:var(--surface);stroke-width:2}
.dot-adapt{fill:var(--series-3);stroke:var(--surface);stroke-width:2}
.bar-energy{fill:var(--series-2);opacity:.82}
.bar-key{opacity:1}
.end-label{font-size:12px;font-weight:600;fill:var(--ink);paint-order:stroke;stroke:var(--surface);stroke-width:3.5px;stroke-linejoin:round}
.end-label-fixed{fill:var(--series-2)} .end-label-adapt{fill:var(--series-3)}
.bar-label{font-size:11.5px;font-weight:600;fill:var(--ink-2);font-variant-numeric:tabular-nums;paint-order:stroke;stroke:var(--surface);stroke-width:3px;stroke-linejoin:round}
.threshold-text{paint-order:stroke;stroke:var(--surface);stroke-width:3px;stroke-linejoin:round}
.hit{fill:transparent;cursor:crosshair}
.crosshair{stroke:var(--muted);stroke-width:1;stroke-dasharray:3 3;opacity:0;pointer-events:none}
.cross-dot{stroke:var(--surface);stroke-width:1.5;pointer-events:none}
.traj-overlay{fill:transparent;cursor:crosshair}
.table-wrap{overflow-x:auto;margin-top:8px}
table.data{border-collapse:collapse;width:100%;font-size:12.5px;font-variant-numeric:tabular-nums}
table.data th,table.data td{padding:7px 10px;text-align:right;border-bottom:1px solid var(--grid);white-space:nowrap}
table.data th:first-child,table.data td:first-child{text-align:left}
table.data thead th{color:var(--ink-2);font-weight:600;border-bottom:1.5px solid var(--axis);position:sticky;top:0;background:var(--surface)}
table.data tbody tr:hover{background:var(--grid)}
.tag{display:inline-block;padding:1px 7px;border-radius:999px;font-size:11px;font-weight:600}
.tag-low{background:var(--band);color:var(--series-1)}
.tag-sat{background:rgba(27,175,122,.14);color:var(--series-3)}
.tag-fixed{background:rgba(235,104,52,.14);color:var(--series-2)}
.two-col{display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1.2fr);gap:18px}
@media (max-width:860px){.tiles{grid-template-columns:repeat(2,1fr)}.two-col{grid-template-columns:1fr}}
.page-foot{color:var(--muted);font-size:12px;line-height:1.7;margin-top:18px}
.viz-tip{position:fixed;z-index:50;max-width:280px;background:var(--tip-bg);color:var(--tip-ink);
  font-size:12px;line-height:1.5;padding:8px 10px;border-radius:8px;pointer-events:none;box-shadow:0 6px 24px rgba(0,0,0,.25);white-space:pre-line}
</style>
</head>`
}

// ---- 几何辅助 ----

type plotGeom struct {
	W, H, mL, mR, mT, mB, pw, ph float64
}

func sweepGeom() plotGeom {
	return plotGeom{W: 960, H: 340, mL: 72, mR: 30, mT: 34, mB: 54, pw: 858, ph: 252}
}

func trajGeom() plotGeom {
	return plotGeom{W: 960, H: 360, mL: 64, mR: 28, mT: 30, mB: 48, pw: 868, ph: 282}
}

// xLog 把 1..100Hz 对数映射到绘图区 x。
func (g plotGeom) xLog(hz float64) float64 {
	return g.mL + (math.Log10(hz)/2.0)*g.pw
}

func (g plotGeom) yLin(v, vmax float64) float64 {
	return g.mT + g.ph*(1-v/vmax)
}

func (g plotGeom) xSec(sec, xmax float64) float64 {
	return g.mL + (float64(sec)/xmax)*g.pw
}

func svgTag(g plotGeom, id, label string) string {
	return fmt.Sprintf(`<svg class="chart" id="%s" viewBox="0 0 %g %g" role="img" aria-label="%s" xmlns="http://www.w3.org/2000/svg">`,
		id, g.W, g.H, esc(label))
}

func num(x float64) string { return strconv.FormatFloat(x, 'f', -1, 64) }

func esc(s string) string { return html.EscapeString(s) }

// ---- 图 1：完整率曲线 ----

func sweepCompletenessSVG(a *Analysis) string {
	g := sweepGeom()
	var b strings.Builder
	b.WriteString(svgTag(g, "chart-comp", "频率扫描完整率曲线：横轴为对数刻度采样频率，纵轴为数据完整率，阴影为 20 到 50Hz 达标区间"))
	// 达标区间阴影与边界
	xLo, xHi := g.xLog(a.Interval.LowHz), g.xLog(a.Interval.HighHz)
	b.WriteString(fmt.Sprintf(`<rect class="band-rect" x="%.1f" y="%g" width="%.1f" height="%g"/>`, xLo, g.mT, xHi-xLo, g.ph))
	b.WriteString(fmt.Sprintf(`<line class="band-edge" x1="%.1f" y1="%g" x2="%.1f" y2="%g"/>`, xLo, g.mT, xLo, g.mT+g.ph))
	b.WriteString(fmt.Sprintf(`<line class="band-edge" x1="%.1f" y1="%g" x2="%.1f" y2="%g"/>`, xHi, g.mT, xHi, g.mT+g.ph))
	b.WriteString(fmt.Sprintf(`<text class="band-label" x="%.1f" y="%g" text-anchor="middle">达标可用区间 %g–%gHz</text>`,
		(xLo+xHi)/2, g.mT+g.ph-12, a.Interval.LowHz, a.Interval.HighHz))
	// 网格与 y 轴标签
	for _, v := range []float64{0, 25, 50, 75, 100} {
		y := g.yLin(v, 100)
		b.WriteString(fmt.Sprintf(`<line class="grid-line" x1="%g" y1="%.1f" x2="%g" y2="%.1f"/>`, g.mL, y, g.mL+g.pw, y))
		b.WriteString(fmt.Sprintf(`<text class="axis-text" x="%g" y="%.1f" text-anchor="end">%g%%</text>`, g.mL-10, y+4, v))
	}
	// 95% 门槛
	y95 := g.yLin(95, 100)
	b.WriteString(fmt.Sprintf(`<line class="threshold-line" x1="%g" y1="%.1f" x2="%g" y2="%.1f"/>`, g.mL, y95, g.mL+g.pw, y95))
	b.WriteString(fmt.Sprintf(`<text class="threshold-text" x="%g" y="%.1f" text-anchor="start">95%% 完整性门槛</text>`, g.mL+8, y95-7))
	// x 轴
	yb := g.mT + g.ph
	b.WriteString(fmt.Sprintf(`<line class="axis-line" x1="%g" y1="%g" x2="%g" y2="%g"/>`, g.mL, yb, g.mL+g.pw, yb))
	for _, hz := range []float64{1, 2, 5, 10, 20, 50, 100} {
		x := g.xLog(hz)
		b.WriteString(fmt.Sprintf(`<line class="axis-line" x1="%.1f" y1="%g" x2="%.1f" y2="%g"/>`, x, yb, x, yb+5))
		b.WriteString(fmt.Sprintf(`<text class="axis-text" x="%.1f" y="%g" text-anchor="middle">%g</text>`, x, yb+20, hz))
	}
	b.WriteString(fmt.Sprintf(`<text class="axis-text" x="%g" y="%g" text-anchor="middle">采样频率 Hz（对数轴）</text>`, g.mL+g.pw/2, g.H-8))
	// 曲线
	var path strings.Builder
	for i, r := range a.Rows {
		x, y := g.xLog(r.Hz), g.yLin(r.Completeness*100, 100)
		if i == 0 {
			path.WriteString(fmt.Sprintf("M%.1f,%.1f", x, y))
		} else {
			path.WriteString(fmt.Sprintf("L%.1f,%.1f", x, y))
		}
	}
	b.WriteString(`<path class="line-comp" d="` + path.String() + `"/>`)
	// 十字线
	b.WriteString(`<line class="crosshair" id="cross-comp" x1="0" y1="` + num(g.mT) + `" x2="0" y2="` + num(g.mT+g.ph) + `"/>`)
	// 点 + 命中区 + 直接标签
	key := map[float64]string{
		a.Interval.LowHz:  "low",
		a.Interval.HighHz: "high",
		a.Profile.MaxHz:   "max",
	}
	for _, r := range a.Rows {
		x, y := g.xLog(r.Hz), g.yLin(r.Completeness*100, 100)
		tip := fmt.Sprintf("%g Hz\n完整率 %.1f%%（等效 %.1f/%d）\n任意相位必中 %d\n样本 %d/时\n掉电 %.2f%%/时",
			r.Hz, r.Completeness*100, r.Captured, r.Total, r.Guaranteed, r.Samples, r.DrainPctPerHour)
		if k, ok := key[r.Hz]; ok {
			b.WriteString(fmt.Sprintf(`<circle class="dot-key" cx="%.1f" cy="%.1f" r="5.5"/>`, x, y))
			switch k {
			case "low":
				b.WriteString(fmt.Sprintf(`<text class="end-label" x="%.1f" y="%.1f" text-anchor="end">下端 %gHz · %.1f%%</text>`, x-9, y-10, r.Hz, r.Completeness*100))
			case "high":
				b.WriteString(fmt.Sprintf(`<text class="end-label end-label-adapt" x="%.1f" y="%.1f" text-anchor="start">饱和 %gHz · 100%%</text>`, x+9, y-10, r.Hz))
			case "max":
				b.WriteString(fmt.Sprintf(`<text class="end-label end-label-fixed" x="%.1f" y="%.1f" text-anchor="end">现状 %gHz · 100%% · 掉电 %.1f%%/时</text>`, x-9, y+36, r.Hz, r.DrainPctPerHour))
			}
		} else {
			b.WriteString(fmt.Sprintf(`<circle class="dot-comp" cx="%.1f" cy="%.1f" r="3.6"/>`, x, y))
		}
		b.WriteString(fmt.Sprintf(`<circle class="hit" cx="%.1f" cy="%.1f" r="15" data-tip="%s" data-cross="cross-comp" data-cx="%.1f"><title>%s</title></circle>`,
			x, y, esc(tip), x, esc(strings.ReplaceAll(tip, "\n", " · "))))
	}
	b.WriteString(`</svg>`)
	return b.String()
}

// ---- 图 2：耗电柱状 ----

func sweepEnergySVG(a *Analysis) string {
	g := sweepGeom()
	const yMax = 32.0
	var b strings.Builder
	b.WriteString(svgTag(g, "chart-energy", "频率扫描耗电柱状图：横轴对数频率，纵轴为占参考电池的每小时掉电百分比"))
	xLo, xHi := g.xLog(a.Interval.LowHz), g.xLog(a.Interval.HighHz)
	b.WriteString(fmt.Sprintf(`<rect class="band-rect" x="%.1f" y="%g" width="%.1f" height="%g"/>`, xLo, g.mT, xHi-xLo, g.ph))
	for _, v := range []float64{0, 10, 20, 30} {
		y := g.yLin(v, yMax)
		b.WriteString(fmt.Sprintf(`<line class="grid-line" x1="%g" y1="%.1f" x2="%g" y2="%.1f"/>`, g.mL, y, g.mL+g.pw, y))
		b.WriteString(fmt.Sprintf(`<text class="axis-text" x="%g" y="%.1f" text-anchor="end">%g%%</text>`, g.mL-10, y+4, v))
	}
	yb := g.mT + g.ph
	b.WriteString(fmt.Sprintf(`<line class="axis-line" x1="%g" y1="%g" x2="%g" y2="%g"/>`, g.mL, yb, g.mL+g.pw, yb))
	for _, hz := range []float64{1, 2, 5, 10, 20, 50, 100} {
		x := g.xLog(hz)
		b.WriteString(fmt.Sprintf(`<line class="axis-line" x1="%.1f" y1="%g" x2="%.1f" y2="%g"/>`, x, yb, x, yb+5))
		b.WriteString(fmt.Sprintf(`<text class="axis-text" x="%.1f" y="%g" text-anchor="middle">%g</text>`, x, yb+20, hz))
	}
	b.WriteString(fmt.Sprintf(`<text class="axis-text" x="%g" y="%g" text-anchor="middle">采样频率 Hz（对数轴）</text>`, g.mL+g.pw/2, g.H-8))
	key := map[float64]bool{a.Interval.LowHz: true, a.Interval.HighHz: true, a.Profile.MaxHz: true}
	const bw = 20.0
	for _, r := range a.Rows {
		xc := g.xLog(r.Hz)
		y := g.yLin(r.DrainPctPerHour, yMax)
		h := yb - y
		cls := "bar-energy"
		if key[r.Hz] {
			cls += " bar-key"
		}
		tip := fmt.Sprintf("%g Hz\n掉电 %.2f%%/时\n能耗 %s mJ/时\n功率 %.1f mW", r.Hz, r.DrainPctPerHour, comma(r.EnergyMJPerHour), r.PowerMW)
		b.WriteString(fmt.Sprintf(`<rect class="%s" x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="3" data-tip="%s"><title>%s</title></rect>`,
			cls, xc-bw/2, y, bw, h, esc(tip), esc(strings.ReplaceAll(tip, "\n", " · "))))
		if key[r.Hz] {
			b.WriteString(fmt.Sprintf(`<text class="bar-label" x="%.1f" y="%.1f" text-anchor="middle">%.2f%%</text>`, xc, y-6, r.DrainPctPerHour))
		}
	}
	b.WriteString(`</svg>`)
	return b.String()
}

// ---- 图 3/4：电量轨迹 ----

func trajectorySVG(id string, cmp Comparison) string {
	g := trajGeom()
	xMax := float64(cmp.DurationSec)
	if cmp.DurationSec <= 0 {
		xMax = 3600
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf(`<svg class="chart" id="chart-traj-%s" data-traj="traj-data-%s" viewBox="0 0 %g %g" role="img" aria-label="%s" xmlns="http://www.w3.org/2000/svg">`,
		id, id, g.W, g.H, esc(cmp.Scenario+"：固定版与自适应版电量随时间轨迹")))
	for _, v := range []float64{0, 20, 40, 60, 80, 100} {
		y := g.yLin(v, 100)
		b.WriteString(fmt.Sprintf(`<line class="grid-line" x1="%g" y1="%.1f" x2="%g" y2="%.1f"/>`, g.mL, y, g.mL+g.pw, y))
		b.WriteString(fmt.Sprintf(`<text class="axis-text" x="%g" y="%.1f" text-anchor="end">%g%%</text>`, g.mL-10, y+4, v))
	}
	yb := g.mT + g.ph
	b.WriteString(fmt.Sprintf(`<line class="axis-line" x1="%g" y1="%g" x2="%g" y2="%g"/>`, g.mL, yb, g.mL+g.pw, yb))
	for m := 0; m <= 60; m += 10 {
		x := g.xSec(float64(m*60), xMax)
		b.WriteString(fmt.Sprintf(`<line class="axis-line" x1="%.1f" y1="%g" x2="%.1f" y2="%g"/>`, x, yb, x, yb+5))
		b.WriteString(fmt.Sprintf(`<text class="axis-text" x="%.1f" y="%g" text-anchor="middle">%dm</text>`, x, yb+20, m))
	}
	b.WriteString(fmt.Sprintf(`<text class="axis-text" x="%g" y="%g" text-anchor="middle">时间（分钟）</text>`, g.mL+g.pw/2, g.H-8))

	dFixed := trajectoryPath(cmp.Fixed.Ticks, g, xMax)
	dAdapt := trajectoryPath(cmp.Adaptive.Ticks, g, xMax)
	b.WriteString(`<path class="line-fixed" d="` + dFixed + `"/>`)
	b.WriteString(`<path class="line-adapt" d="` + dAdapt + `"/>`)

	// 端点标记与直接标签
	lastF := cmp.Fixed.Ticks[len(cmp.Fixed.Ticks)-1]
	lastA := cmp.Adaptive.Ticks[len(cmp.Adaptive.Ticks)-1]
	xf, yf := g.xSec(float64(lastF.Sec), xMax), g.yLin(lastF.BatteryPct, 100)
	xa, ya := g.xSec(float64(lastA.Sec), xMax), g.yLin(lastA.BatteryPct, 100)
	b.WriteString(fmt.Sprintf(`<circle class="dot-fixed" cx="%.1f" cy="%.1f" r="5"/>`, xf, yf))
	b.WriteString(fmt.Sprintf(`<circle class="dot-adapt" cx="%.1f" cy="%.1f" r="5"/>`, xa, ya))
	// 固定版端点标签：低电量图在 30 分钟处（x 中部），页面图在右端。
	if cmp.Fixed.EmptyAtSec > 0 {
		b.WriteString(fmt.Sprintf(`<text class="end-label end-label-fixed" x="%.1f" y="%.1f" text-anchor="middle">固定耗尽 %s（%.1f 分钟）</text>`,
			xf, yf-12, pct1(lastF.BatteryPct), float64(lastF.Sec)/60))
	} else {
		b.WriteString(fmt.Sprintf(`<text class="end-label end-label-fixed" x="%.1f" y="%.1f" text-anchor="end">固定结束 %s</text>`,
			xf-8, yf-10, pct2(lastF.BatteryPct)))
	}
	if cmp.Adaptive.EmptyAtSec > 0 {
		b.WriteString(fmt.Sprintf(`<text class="end-label end-label-adapt" x="%.1f" y="%.1f" text-anchor="end">自适应耗尽 %s</text>`,
			xa-8, ya-10, pct1(lastA.BatteryPct)))
	} else {
		b.WriteString(fmt.Sprintf(`<text class="end-label end-label-adapt" x="%.1f" y="%.1f" text-anchor="end">自适应结束 %s</text>`,
			xa-8, ya-10, pct2(lastA.BatteryPct)))
	}

	// 十字线与跟随点
	b.WriteString(fmt.Sprintf(`<line class="crosshair" id="cross-traj-%s" x1="0" y1="%g" x2="0" y2="%g"/>`, id, g.mT, g.mT+g.ph))
	b.WriteString(fmt.Sprintf(`<circle class="cross-dot dot-fixed" id="cdot-f-%s" r="5" cx="-20" cy="-20"/>`, id))
	b.WriteString(fmt.Sprintf(`<circle class="cross-dot dot-adapt" id="cdot-a-%s" r="5" cx="-20" cy="-20"/>`, id))
	b.WriteString(fmt.Sprintf(`<rect class="traj-overlay" x="%g" y="%g" width="%g" height="%g" data-ml="%g" data-mt="%g" data-ph="%g" data-pw="%g" data-xmax="%g"/>`,
		g.mL, g.mT, g.pw, g.ph, g.mL, g.mT, g.ph, g.pw, xMax))
	b.WriteString(`</svg>`)
	return b.String()
}

func trajectoryPath(ticks []Tick, g plotGeom, xMax float64) string {
	var b strings.Builder
	for i, tk := range ticks {
		x := g.xSec(float64(tk.Sec), xMax)
		y := g.yLin(tk.BatteryPct, 100)
		if i == 0 {
			b.WriteString(fmt.Sprintf("M%.1f,%.1f", x, y))
		} else {
			b.WriteString(fmt.Sprintf("L%.1f,%.1f", x, y))
		}
	}
	return b.String()
}

// ---- 表格 ----

func sweepTable(a *Analysis) string {
	var b strings.Builder
	b.WriteString(`<table class="data"><thead><tr><th>频率 Hz</th><th>样本数/时</th><th>命中/总数</th><th>完整率</th><th>功率 mW</th><th>能耗 mJ/时</th><th>掉电 %/时</th><th>标记</th></tr></thead><tbody>`)
	for _, r := range a.Rows {
		tag := ""
		switch {
		case r.Hz == a.Interval.LowHz:
			tag = `<span class="tag tag-low">区间下端</span>`
		case r.Hz == a.Interval.HighHz:
			tag = `<span class="tag tag-sat">饱和点</span>`
		case r.Hz == a.Profile.MaxHz:
			tag = `<span class="tag tag-fixed">现状写死</span>`
		}
		b.WriteString(fmt.Sprintf(`<tr><td>%g</td><td>%d</td><td>%.1f/%d</td><td>%s</td><td>%.1f</td><td>%s</td><td>%s</td><td>%s</td></tr>`,
			r.Hz, r.Samples, r.Captured, r.Total, pct1(r.Completeness*100), r.PowerMW, comma(r.EnergyMJPerHour), pct2(r.DrainPctPerHour), tag))
	}
	b.WriteString(`</tbody></table>`)
	return b.String()
}

func matrixTable(a *Analysis) string {
	var b strings.Builder
	b.WriteString(`<table class="data"><thead><tr><th>传感器</th><th>电量档</th><th>电量代表值</th><th>计划频率 Hz</th><th>功率 mW</th><th>掉电 %/时</th></tr></thead><tbody>`)
	for _, r := range a.Matrix {
		b.WriteString(fmt.Sprintf(`<tr><td>%s</td><td>%s</td><td>%.0f%%</td><td>%g</td><td>%.1f</td><td>%s</td></tr>`,
			esc(r.Sensor), esc(r.TierLabel), r.BatteryPct, r.PlannedHz, r.PowerMW, pct2(r.DrainPctPerHour)))
	}
	b.WriteString(`</tbody></table>`)
	return b.String()
}

func flapTable(a *Analysis) string {
	var b strings.Builder
	b.WriteString(`<table class="data"><thead><tr><th>压力场景</th><th>期望变化</th><th>实际切换</th><th>锁定频率</th></tr></thead><tbody>`)
	b.WriteString(fmt.Sprintf(`<tr><td>每 %ds 交替 · %ds</td><td>%d 次</td><td><strong>%d 次</strong></td><td>%.0fHz（无抖动切换）</td></tr>`,
		a.FlapFast.AltSec, a.FlapFast.DurationSec, a.FlapFast.RawTargetChanges, a.FlapFast.AppliedSwitches, a.FlapFast.MinAppliedHz))
	b.WriteString(fmt.Sprintf(`<tr><td>每 %ds 切换 · %ds</td><td>%d 次</td><td>%d 次</td><td>%.0f–%.0fHz 全部落地</td></tr>`,
		a.FlapSlow.AltSec, a.FlapSlow.DurationSec, a.FlapSlow.RawTargetChanges, a.FlapSlow.AppliedSwitches, a.FlapSlow.MinAppliedHz, a.FlapSlow.MaxAppliedHz))
	b.WriteString(`</tbody></table>`)
	return b.String()
}

func eventTable(a *Analysis) string {
	evs := adaptiveEvents(a)
	var b strings.Builder
	b.WriteString(`<table class="data"><thead><tr><th>时刻</th><th>Hz 变化</th><th>原因</th><th>电量</th></tr></thead><tbody>`)
	for _, ev := range evs {
		b.WriteString(fmt.Sprintf(`<tr><td>%s</td><td>%g → %g</td><td>%s</td><td>%.1f%%</td></tr>`,
			ev.At.Format("15:04:05"), ev.FromHz, ev.ToHz, reasonCN(ev.Reason), ev.BatteryPct))
	}
	b.WriteString(`</tbody></table>`)
	return b.String()
}

// ---- 脚本与内嵌数据 ----

func jsBlock(a *Analysis) string {
	pageData := trajDataJSON(a.Page)
	lowData := trajDataJSON(a.Low)
	js := `<script type="application/json" id="traj-data-page">` + pageData + `</script>
<script type="application/json" id="traj-data-low">` + lowData + `</script>
<script>
(function(){
  var root=document.documentElement;
  var btn=document.getElementById('theme-toggle');
  function effectiveDark(){
    var t=root.getAttribute('data-theme');
    if(t==='dark')return true; if(t==='light')return false;
    return window.matchMedia('(prefers-color-scheme: dark)').matches;
  }
  btn.addEventListener('click',function(){
    root.setAttribute('data-theme', effectiveDark()?'light':'dark');
  });
  var tip=document.getElementById('tip');
  document.addEventListener('mouseover',function(e){
    var el=e.target.closest?e.target.closest('[data-tip]'):null;
    if(!el)return;
    tip.textContent=el.getAttribute('data-tip')||'';
    tip.hidden=false;
    var ch=el.getAttribute('data-cross');
    if(ch){var line=document.getElementById(ch);if(line){line.setAttribute('x1',el.getAttribute('data-cx'));line.setAttribute('x2',el.getAttribute('data-cx'));line.style.opacity=1;}}
  });
  document.addEventListener('mousemove',function(e){
    if(tip.hidden)return;
    tip.style.left=Math.min(e.clientX+14,window.innerWidth-300)+'px';
    tip.style.top=(e.clientY+14)+'px';
  });
  document.addEventListener('mouseout',function(e){
    var el=e.target.closest?e.target.closest('[data-tip]'):null;
    if(!el)return;
    tip.hidden=true;
    document.querySelectorAll('.crosshair').forEach(function(l){l.style.opacity=0;});
  });
  function nearest(pts,sec){
    var best=pts[0],bd=Infinity;
    for(var i=0;i<pts.length;i++){var d=Math.abs(pts[i][0]-sec);if(d<bd){bd=d;best=pts[i];}}
    return best;
  }
  document.querySelectorAll('svg[data-traj]').forEach(function(svg){
    var data=JSON.parse(document.getElementById(svg.getAttribute('data-traj')).textContent);
    var ov=svg.querySelector('.traj-overlay'),cross=svg.querySelector('.crosshair');
    var df=svg.querySelector('#cdot-f-'+svg.getAttribute('data-traj').replace('traj-data-',''));
    var da=svg.querySelector('#cdot-a-'+svg.getAttribute('data-traj').replace('traj-data-',''));
    var mL=parseFloat(ov.dataset.ml),mT=parseFloat(ov.dataset.mt),ph=parseFloat(ov.dataset.ph),pw=parseFloat(ov.dataset.pw),xmax=parseFloat(ov.dataset.xmax);
    function X(sec){return mL+sec/xmax*pw;}
    function Y(b){return mT+ph*(1-b/100);}
    ov.addEventListener('mousemove',function(ev){
      var r=svg.getBoundingClientRect();
      var vx=(ev.clientX-r.left)/r.width*parseFloat(svg.viewBox.baseVal.width);
      var sec=Math.max(0,Math.min(xmax,(vx-mL)/pw*xmax));
      var pf=nearest(data.fixed,sec),pa=nearest(data.adapt,sec);
      cross.setAttribute('x1',X(pf[0]));cross.setAttribute('x2',X(pf[0]));cross.style.opacity=1;
      df.setAttribute('cx',X(pf[0]));df.setAttribute('cy',Y(pf[1]));df.style.opacity=1;
      da.setAttribute('cx',X(pa[0]));da.setAttribute('cy',Y(pa[1]));da.style.opacity=1;
      tip.textContent='第 '+(pf[0]/60).toFixed(1)+' 分钟\n固定 '+(pf[1]).toFixed(1)+'%　自适应 '+(pa[1]).toFixed(1)+'%';
      tip.hidden=false;
      tip.style.left=Math.min(ev.clientX+14,window.innerWidth-300)+'px';
      tip.style.top=(ev.clientY+14)+'px';
    });
    ov.addEventListener('mouseleave',function(){
      cross.style.opacity=0;df.style.opacity=0;da.style.opacity=0;tip.hidden=true;
    });
  });
})();
</script>`
	return js
}

func trajDataJSON(cmp Comparison) string {
	sample := func(ticks []Tick) [][2]float64 {
		out := make([][2]float64, 0, len(ticks)/10+2)
		for i, tk := range ticks {
			if i%10 == 0 || i == len(ticks)-1 {
				out = append(out, [2]float64{float64(tk.Sec), tk.BatteryPct})
			}
		}
		return out
	}
	payload := map[string][][2]float64{
		"fixed": sample(cmp.Fixed.Ticks),
		"adapt": sample(cmp.Adaptive.Ticks),
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return "{}"
	}
	return string(b)
}
