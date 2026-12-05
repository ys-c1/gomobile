package deeplink

// reportHTML 是自包含报告模板：无外部资源，数据经 template.JS 内嵌。
const reportHTML = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>深链截断标定报告</title>
<style>
  .viz-root {
    color-scheme: light;
    --surface-1: #fcfcfb;
    --page: #f9f9f7;
    --text-primary: #0b0b0b;
    --text-secondary: #52514e;
    --text-muted: #898781;
    --series-1: #2a78d6;
    --series-2: #eb6834;
    --grid: #e1e0d9;
    --axis: #c3c2b7;
    --border: rgba(11,11,11,0.10);
    --band: rgba(42,120,214,0.08);
  }
  @media (prefers-color-scheme: dark) {
    :root:where(:not([data-theme="light"])) .viz-root {
      color-scheme: dark;
      --surface-1: #1a1a19;
      --page: #0d0d0d;
      --text-primary: #f0efec;
      --text-secondary: #c3c2b7;
      --text-muted: #898781;
      --series-1: #3987e5;
      --series-2: #d95926;
      --grid: #2c2c2a;
      --axis: #383835;
      --border: rgba(255,255,255,0.10);
      --band: rgba(57,135,229,0.14);
    }
  }
  :root[data-theme="dark"] .viz-root {
    color-scheme: dark;
    --surface-1: #1a1a19;
    --page: #0d0d0d;
    --text-primary: #f0efec;
    --text-secondary: #c3c2b7;
    --text-muted: #898781;
    --series-1: #3987e5;
    --series-2: #d95926;
    --grid: #2c2c2a;
    --axis: #383835;
    --border: rgba(255,255,255,0.10);
    --band: rgba(57,135,229,0.14);
  }
  * { box-sizing: border-box; }
  body {
    margin: 0;
    background: var(--page);
    color: var(--text-primary);
    font: 14px/1.6 system-ui, -apple-system, "Segoe UI", sans-serif;
  }
  .viz-root { max-width: 980px; margin: 0 auto; padding: 32px 24px 56px; }
  header { display: flex; align-items: flex-start; justify-content: space-between; gap: 16px; margin-bottom: 24px; }
  h1 { font-size: 22px; margin: 0 0 6px; }
  .sub { color: var(--text-secondary); font-size: 13px; margin: 0; }
  .theme-btn {
    flex: none; border: 1px solid var(--border); background: var(--surface-1);
    color: var(--text-secondary); border-radius: 8px; padding: 7px 12px;
    font: inherit; cursor: pointer;
  }
  .theme-btn:hover { color: var(--text-primary); }
  .tiles { display: grid; grid-template-columns: repeat(4, 1fr); gap: 12px; margin-bottom: 20px; }
  @media (max-width: 760px) { .tiles { grid-template-columns: repeat(2, 1fr); } }
  .tile {
    background: var(--surface-1); border: 1px solid var(--border);
    border-radius: 12px; padding: 14px 16px;
  }
  .tile .label { color: var(--text-muted); font-size: 12px; margin-bottom: 6px; }
  .tile .value { font-size: 24px; font-weight: 600; }
  .tile .note { color: var(--text-secondary); font-size: 12px; margin-top: 4px; }
  .card {
    background: var(--surface-1); border: 1px solid var(--border);
    border-radius: 12px; padding: 20px; margin-bottom: 20px;
  }
  .card h2 { font-size: 16px; margin: 0 0 4px; }
  .card .desc { color: var(--text-secondary); font-size: 13px; margin: 0 0 14px; }
  .legend { display: flex; gap: 20px; flex-wrap: wrap; margin-bottom: 10px; }
  .legend .item { display: flex; align-items: center; gap: 8px; color: var(--text-secondary); font-size: 13px; }
  .legend .key { width: 18px; height: 0; border-top: 2px solid; border-radius: 2px; }
  .legend .key.dot { height: 9px; width: 9px; border: 2px solid var(--surface-1); border-radius: 50%; border-top-width: 2px; }
  .chart-wrap { position: relative; }
  svg.chart { width: 100%; height: auto; display: block; }
  .grid-line { stroke: var(--grid); stroke-width: 1; }
  .axis-line { stroke: var(--axis); stroke-width: 1; }
  .tick-text { fill: var(--text-muted); font-size: 11px; }
  .axis-title { fill: var(--text-secondary); font-size: 12px; }
  .series-line { fill: none; stroke-width: 2; stroke-linejoin: round; stroke-linecap: round; }
  .marker { stroke: var(--surface-1); stroke-width: 2; }
  .band-rect { fill: var(--band); }
  .band-label { fill: var(--text-secondary); font-size: 11px; }
  .crosshair { stroke: var(--text-muted); stroke-width: 1; opacity: 0; }
  .tooltip {
    position: absolute; pointer-events: none; opacity: 0; z-index: 5;
    background: var(--surface-1); border: 1px solid var(--border); border-radius: 10px;
    padding: 10px 12px; min-width: 168px; box-shadow: 0 6px 20px rgba(0,0,0,0.12);
    font-size: 12px;
  }
  .tooltip .tt-title { color: var(--text-primary); font-weight: 600; margin-bottom: 6px; }
  .tooltip .row { display: flex; align-items: center; gap: 8px; margin: 3px 0; color: var(--text-secondary); }
  .tooltip .row .k { width: 16px; height: 0; border-top: 2px solid; flex: none; }
  .tooltip .row .v { margin-left: auto; color: var(--text-primary); font-weight: 600; font-variant-numeric: tabular-nums; }
  table { width: 100%; border-collapse: collapse; font-size: 13px; }
  th, td { text-align: right; padding: 8px 10px; border-bottom: 1px solid var(--grid); font-variant-numeric: tabular-nums; }
  th:first-child, td:first-child, th:last-child, td:last-child { text-align: left; }
  th { color: var(--text-muted); font-weight: 500; }
  td { color: var(--text-secondary); }
  .findings { margin: 0; padding-left: 0; list-style: none; }
  .findings li { padding: 10px 0 10px 28px; position: relative; border-bottom: 1px solid var(--grid); color: var(--text-secondary); }
  .findings li:last-child { border-bottom: 0; }
  .findings li::before {
    content: ""; position: absolute; left: 4px; top: 17px; width: 8px; height: 8px;
    border-radius: 50%; background: var(--series-1);
  }
  .findings li.warn::before { background: var(--series-2); }
  .findings strong { color: var(--text-primary); }
  code { background: var(--grid); border-radius: 4px; padding: 1px 5px; font-size: 12px; }
  .foot { color: var(--text-muted); font-size: 12px; margin-top: 8px; }
</style>
</head>
<body>
<div class="viz-root">
  <header>
    <div>
      <h1>深链参数截断标定报告</h1>
      <p class="sub">生成于 {{.V.GeneratedS}} · 模拟设备 {{comma .V.DevicesT}} 台 · 截断点区间 {{comma .V.MinCutT}}–{{comma .V.MaxCutT}} 字节</p>
    </div>
    <button class="theme-btn" id="themeBtn" type="button">切换深色</button>
  </header>

  <section class="tiles" aria-label="关键结论">
    <div class="tile"><div class="label">可靠长度（外置下界）</div><div class="value">{{comma .V.ReliableLenT}} B</div><div class="note">内联参数不得超过</div></div>
    <div class="tile"><div class="label">短链容量（外置上界）</div><div class="value">{{comma .V.MaxPayloadT}} B</div><div class="note">超过即拒绝生成</div></div>
    <div class="tile"><div class="label">必须外置体量区间</div><div class="value">{{comma .V.ExternalLoT}}–{{comma .V.ExternalHiT}} B</div><div class="note">下界可靠长度，上界短链容量</div></div>
    <div class="tile"><div class="label">短链有效期</div><div class="value">{{.V.DefaultTTLS}}</div><div class="note">上限 {{.V.MaxTTLS}}，到期不可解析</div></div>
  </section>

  <section class="card">
    <h2>参数长度与截断概率</h2>
    <p class="desc">单台设备截断点固定，群体内截断点均匀分布，因此超限概率在带内随长度线性上升；带外分别恒为 0 与 1。阴影为截断分布带。</p>
    <div class="legend" id="legend"></div>
    <div class="chart-wrap" id="chartWrap">
      <svg class="chart" id="chart" role="img" aria-label="参数长度与截断概率折线图"></svg>
      <div class="tooltip" id="tooltip"></div>
    </div>
  </section>

  <section class="card">
    <h2>观测明细</h2>
    <p class="desc">理论值与蒙特卡洛实测对照；偏差来自有限设备采样。</p>
    <table id="obsTable">
      <thead><tr><th>参数长度（字节）</th><th>理论截断概率</th><th>实测截断概率</th><th>偏差</th></tr></thead>
      <tbody></tbody>
    </table>
  </section>

  <section class="card">
    <h2>排查与处置结论</h2>
    <ul class="findings">
      <li><strong>系统截断成立，编码丢失与解析丢弃排除。</strong>落地链是原始链的严格前缀、长度变短且后半段整段消失；编码丢失应等长而字节改写，解析丢弃则要求原始串完整到达。</li>
      <li><strong>截断点固定。</strong>同一设备重复试验切点不变，落点在 {{comma .V.MinCutT}}–{{comma .V.MaxCutT}} 字节的机型分布带内。</li>
      <li><strong>超限概率随长度线性上升。</strong>长度不超过 {{comma .V.ReliableLenT}} 字节时概率为 0，达到 {{comma .V.MaxCutT}} 字节后恒为 1，带内为分段线性。</li>
      <li class="warn"><strong>必须外置的参数体量区间：{{comma .V.ExternalLoT}}–{{comma .V.ExternalHiT}} 字节。</strong>下界由可靠长度定，上界由短链容量定；区间内置换短链，超过上界直接拒绝。</li>
      <li><strong>短链强制过期。</strong>默认 TTL {{.V.DefaultTTLS}}、上限 {{.V.MaxTTLS}}；到期记录在解析与清扫两条路径上都不可再还原，旧链接不会永久可解析。</li>
    </ul>
    <p class="foot">数据由 <code>gomobile measure</code> 蒙特卡洛标定生成，曲线与阈值均可在 <code>internal/deeplink/truncate.go</code> 复算。</p>
  </section>
</div>

<script type="application/json" id="report-data">{{.DataJSON}}</script>
<script>
(function () {
  "use strict";
  var data = JSON.parse(document.getElementById("report-data").textContent);
  var css = function (name) {
    return getComputedStyle(document.querySelector(".viz-root")).getPropertyValue(name).trim();
  };
  var pct = function (x) { return (x * 100).toFixed(1) + "%"; };
  var kb = function (n) { return n < 1024 ? String(n) : (n / 1024) + "K"; };

  // 明暗切换：data-theme 优先，其次跟随系统。
  var root = document.documentElement;
  var btn = document.getElementById("themeBtn");
  function currentTheme() {
    return root.getAttribute("data-theme") ||
      (window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light");
  }
  btn.addEventListener("click", function () {
    root.setAttribute("data-theme", currentTheme() === "dark" ? "light" : "dark");
    btn.textContent = currentTheme() === "dark" ? "切换浅色" : "切换深色";
    render();
  });
  btn.textContent = currentTheme() === "dark" ? "切换浅色" : "切换深色";

  // 图例（两个系列，身份不只靠颜色）。
  var legend = document.getElementById("legend");
  [
    { name: "理论截断概率", color: "--series-1", dot: false },
    { name: "实测截断概率（蒙特卡洛）", color: "--series-2", dot: true }
  ].forEach(function (s) {
    var item = document.createElement("div");
    item.className = "item";
    var key = document.createElement("span");
    key.className = "key" + (s.dot ? " dot" : "");
    key.style.borderColor = css(s.color);
    if (s.dot) { key.style.background = css(s.color); key.style.borderTopColor = css(s.color); }
    var label = document.createElement("span");
    label.textContent = s.name;
    item.appendChild(key);
    item.appendChild(label);
    legend.appendChild(item);
  });

  var W = 920, H = 420, M = { top: 24, right: 28, bottom: 52, left: 64 };
  var iw = W - M.left - M.right, ih = H - M.top - M.bottom;
  var svg = document.getElementById("chart");
  svg.setAttribute("viewBox", "0 0 " + W + " " + H);
  var NS = "http://www.w3.org/2000/svg";
  function el(tag, attrs) {
    var node = document.createElementNS(NS, tag);
    for (var k in attrs) { node.setAttribute(k, attrs[k]); }
    return node;
  }
  var xMin = data.points[0].length, xMax = data.points[data.points.length - 1].length;
  var x = function (n) { return M.left + (n - xMin) / (xMax - xMin) * iw; };
  var y = function (p) { return M.top + (1 - p) * ih; };

  var wrap = document.getElementById("chartWrap");
  var tooltip = document.getElementById("tooltip");
  var crosshair, focusRing, hoverIdx = -1;

  function render() {
    while (svg.firstChild) { svg.removeChild(svg.firstChild); }
    var c1 = css("--series-1"), c2 = css("--series-2");

    // 截断分布带背景。
    svg.appendChild(el("rect", {
      "class": "band-rect",
      x: x(data.minCut), y: M.top, width: Math.max(1, x(data.maxCut) - x(data.minCut)), height: ih
    }));
    var bandText = el("text", { "class": "band-label", x: x((data.minCut + data.maxCut) / 2), y: M.top + 14, "text-anchor": "middle" });
    bandText.textContent = "截断分布带 " + kb(data.minCut) + "–" + kb(data.maxCut) + " B";
    svg.appendChild(bandText);

    // 网格与轴刻度。
    [0, 0.25, 0.5, 0.75, 1].forEach(function (p) {
      svg.appendChild(el("line", { "class": "grid-line", x1: M.left, x2: M.left + iw, y1: y(p), y2: y(p) }));
      var t = el("text", { "class": "tick-text", x: M.left - 8, y: y(p) + 4, "text-anchor": "end" });
      t.textContent = pct(p);
      svg.appendChild(t);
    });
    data.points.forEach(function (pt) {
      svg.appendChild(el("line", { "class": "grid-line", x1: x(pt.length), x2: x(pt.length), y1: M.top, y2: M.top + ih }));
      var t = el("text", { "class": "tick-text", x: x(pt.length), y: M.top + ih + 18, "text-anchor": "middle" });
      t.textContent = kb(pt.length);
      svg.appendChild(t);
    });
    svg.appendChild(el("line", { "class": "axis-line", x1: M.left, x2: M.left + iw, y1: M.top + ih, y2: M.top + ih }));
    svg.appendChild(el("line", { "class": "axis-line", x1: M.left, x2: M.left, y1: M.top, y2: M.top + ih }));
    var xt = el("text", { "class": "axis-title", x: M.left + iw / 2, y: H - 10, "text-anchor": "middle" });
    xt.textContent = "深链参数长度（字节）";
    svg.appendChild(xt);
    var yt = el("text", { "class": "axis-title", x: 16, y: M.top + ih / 2, "text-anchor": "middle", transform: "rotate(-90 16 " + (M.top + ih / 2) + ")" });
    yt.textContent = "截断概率";
    svg.appendChild(yt);

    function pathOf(key) {
      return data.points.map(function (pt, i) {
        return (i === 0 ? "M" : "L") + x(pt.length).toFixed(2) + " " + y(pt[key]).toFixed(2);
      }).join(" ");
    }
    svg.appendChild(el("path", { "class": "series-line", d: pathOf("theory"), stroke: c1 }));
    svg.appendChild(el("path", { "class": "series-line", d: pathOf("empirical"), stroke: c2 }));
    data.points.forEach(function (pt) {
      svg.appendChild(el("circle", { "class": "marker", cx: x(pt.length), cy: y(pt.empirical), r: 4, fill: c2 }));
    });

    crosshair = el("line", { "class": "crosshair", y1: M.top, y2: M.top + ih });
    focusRing = el("circle", { r: 7, fill: "none", stroke: css("--text-muted"), "stroke-width": 1.5, opacity: 0 });
    svg.appendChild(crosshair);
    svg.appendChild(focusRing);
  }

  function showTooltip(i) {
    hoverIdx = i;
    var pt = data.points[i];
    crosshair.setAttribute("x1", x(pt.length));
    crosshair.setAttribute("x2", x(pt.length));
    crosshair.setAttribute("opacity", 1);
    focusRing.setAttribute("cx", x(pt.length));
    focusRing.setAttribute("cy", y(pt.empirical));
    focusRing.setAttribute("opacity", 1);
    while (tooltip.firstChild) { tooltip.removeChild(tooltip.firstChild); }
    var title = document.createElement("div");
    title.className = "tt-title";
    title.textContent = "长度 " + pt.length.toLocaleString("en-US") + " 字节";
    tooltip.appendChild(title);
    [
      { name: "理论", val: pct(pt.theory), color: "--series-1" },
      { name: "实测", val: pct(pt.empirical), color: "--series-2" }
    ].forEach(function (r) {
      var row = document.createElement("div");
      row.className = "row";
      var k = document.createElement("span");
      k.className = "k";
      k.style.borderColor = css(r.color);
      var name = document.createElement("span");
      name.textContent = r.name;
      var v = document.createElement("span");
      v.className = "v";
      v.textContent = r.val;
      row.appendChild(k); row.appendChild(name); row.appendChild(v);
      tooltip.appendChild(row);
    });
    var rect = wrap.getBoundingClientRect();
    var px = x(pt.length) / W * rect.width;
    tooltip.style.opacity = 1;
    var tw = tooltip.offsetWidth || 180;
    tooltip.style.left = Math.min(Math.max(8, px + 14), rect.width - tw - 8) + "px";
    tooltip.style.top = "12px";
  }
  function hideTooltip() {
    hoverIdx = -1;
    tooltip.style.opacity = 0;
    crosshair.setAttribute("opacity", 0);
    focusRing.setAttribute("opacity", 0);
  }
  function nearest(evt) {
    var rect = svg.getBoundingClientRect();
    var mx = (evt.clientX - rect.left) / rect.width * W;
    var best = 0, bd = Infinity;
    data.points.forEach(function (pt, i) {
      var d = Math.abs(x(pt.length) - mx);
      if (d < bd) { bd = d; best = i; }
    });
    return best;
  }
  svg.addEventListener("pointermove", function (e) { showTooltip(nearest(e)); });
  svg.addEventListener("pointerleave", hideTooltip);
  svg.setAttribute("tabindex", "0");
  svg.addEventListener("keydown", function (e) {
    if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") { return; }
    e.preventDefault();
    var i = hoverIdx < 0 ? 0 : hoverIdx + (e.key === "ArrowRight" ? 1 : -1);
    i = Math.max(0, Math.min(data.points.length - 1, i));
    showTooltip(i);
  });

  // 表格视图：不依赖悬停也能拿到全部数值。
  var tbody = document.querySelector("#obsTable tbody");
  data.points.forEach(function (pt) {
    var tr = document.createElement("tr");
    var diff = pt.empirical - pt.theory;
    [
      pt.length.toLocaleString("en-US"),
      pct(pt.theory),
      pct(pt.empirical),
      (diff >= 0 ? "+" : "") + (diff * 100).toFixed(1) + " pp"
    ].forEach(function (txt, ci) {
      var cell = document.createElement(ci === 0 ? "th" : "td");
      cell.scope = ci === 0 ? "row" : null;
      cell.textContent = txt;
      tr.appendChild(cell);
    });
    tbody.appendChild(tr);
  });

  render();
  window.addEventListener("resize", render);
})();
</script>
</body>
</html>
`
