#!/usr/bin/env python3
"""根据 artifacts/data 的实验产物生成分析图（浅色主题，dataviz 参考调色板）。

输入：artifacts/data/{summary.json,window.json,candidates.json,sweep.csv}
输出：artifacts/charts/fig1..fig5 *.png

运行：python3 analysis/plot.py
字体：优先使用本机 Noto Sans CJK SC；Bold 实例由 analysis/fonts 提供
（用 fontTools 从可变字重 TTF 实例化 wght=700 得到）。
"""
import csv
import json
import re
import unicodedata
from pathlib import Path

import matplotlib
matplotlib.use("Agg")
import matplotlib.pyplot as plt
from matplotlib import font_manager
from matplotlib.patches import Patch, FancyBboxPatch, Rectangle, Circle

ROOT = Path(__file__).resolve().parents[1]
DATA = ROOT / "artifacts" / "data"
OUT = ROOT / "artifacts" / "charts"
OUT.mkdir(parents=True, exist_ok=True)

# --- 中文字体：Regular 用本机可变字体默认实例，Bold 用实例化静态字重 ---
_REG = Path("/home/ys/.local/share/fonts/NotoSansCJKsc-Regular.ttf")
_BOLD = ROOT / "analysis" / "fonts" / "NotoSansCJKsc-Bold.ttf"
for _fp in (_REG, _BOLD):
    if _fp.exists():
        font_manager.fontManager.addfont(str(_fp))
plt.rcParams["font.sans-serif"] = ["Noto Sans CJK SC", "Noto Sans CJK JP", "DejaVu Sans"]
plt.rcParams["font.family"] = "sans-serif"
plt.rcParams["axes.unicode_minus"] = False

# --- dataviz 参考调色板（light, surface #fcfcfb） ---
SURFACE = "#fcfcfb"
WHITE = "#ffffff"
INK = "#0b0b0b"
INK2 = "#52514e"
MUTED = "#898781"
GRID = "#e1e0d9"
AXIS = "#c3c2b7"
BLUE = "#2a78d6"        # 序列1：耗时 / 速度
ORANGE = "#eb6834"      # 序列2：误差 / 代价
AQUA = "#1baf7a"        # 序列3：缓存命中 / 可行
RED = "#d03b3b"         # 状态 critical
RED_S = "#e34948"       # 分类红（问题路径）
YELLOW = "#eda100"      # 状态 warning
GRAY = "#898781"
ORANGE_LT = "#f4b8a2"
AQUA_DK = "#147a57"
BLUE_CARD = "#dcebfb"
ORANGE_CARD = "#fde7dd"
NEUTRAL_PILL = "#f4f3ef"


# ---------------------------------------------------------------------------
# 文本布局助手（中文按显示宽度折行，避免 matplotlib wrap 对 CJK 不生效）
# ---------------------------------------------------------------------------
def _cw(ch):
    return 2 if unicodedata.east_asian_width(ch) in ("W", "F") else 1


def wrap_cjk(text, max_cols):
    """按显示宽度贪心折行：CJK/全角字符逐字，连续 ASCII 词（数字、标识符、
    公式片段）作为整体不被拆断；超长 ASCII 词才硬切。"""
    out = []
    token_re = re.compile(r"[A-Za-z0-9_./=()%+\-]+|\s+|[^\x00-\x7f]|.")
    for para in text.split("\n"):
        line, w = "", 0
        for tok in token_re.findall(para):
            tw = sum(_cw(c) for c in tok)
            if tok.isspace():
                if w == 0:
                    continue
                if w + tw > max_cols:
                    out.append(line.rstrip())
                    line, w = "", 0
                else:
                    line += tok
                    w += tw
                continue
            if w + tw > max_cols and line:
                out.append(line.rstrip())
                line, w = "", 0
                if tw > max_cols:  # 单个超长词：按宽度硬切
                    buf = ""
                    bw = 0
                    for ch in tok:
                        cw = _cw(ch)
                        if bw + cw > max_cols:
                            out.append(buf)
                            buf, bw = ch, cw
                        else:
                            buf += ch
                            bw += cw
                    tok, tw = buf, bw
            line += tok
            w += tw
        out.append(line.rstrip())
    return out


def text_w_units(s, fs, pt_per_unit_x):
    """估算文本在数据 x 单位下的宽度（CJK 约 1em，ASCII 约 0.56em）。"""
    wpt = 0.0
    for ch in s:
        wpt += fs if _cw(ch) == 2 else fs * 0.56
    return wpt / pt_per_unit_x


def draw_paragraph(ax, x, y_top, text, max_cols, fs, color, pt_per_unit_y,
                   leading=1.55, weight="normal"):
    """从 y_top 向下画折行段落，返回最后一行底部的 y。"""
    pitch = fs * leading / pt_per_unit_y
    y = y_top
    for ln in wrap_cjk(text, max_cols):
        ax.text(x, y, ln, fontsize=fs, color=color, va="top", ha="left",
                fontweight=weight, zorder=6)
        y -= pitch
    return y


def load():
    summary = json.loads((DATA / "summary.json").read_text(encoding="utf-8"))
    window = json.loads((DATA / "window.json").read_text(encoding="utf-8"))
    candidates = json.loads((DATA / "candidates.json").read_text(encoding="utf-8"))["candidates"]
    sweep = []
    with (DATA / "sweep.csv").open(encoding="utf-8") as f:
        for row in csv.DictReader(f):
            sweep.append({k: float(v) for k, v in row.items()})
    return summary, window, candidates, sweep


def style_ax(ax, xgrid=False):
    ax.set_facecolor(SURFACE)
    for side in ("top", "right"):
        ax.spines[side].set_visible(False)
    for side in ("left", "bottom"):
        ax.spines[side].set_color(AXIS)
        ax.spines[side].set_linewidth(1.0)
    ax.tick_params(colors=INK2, labelsize=10, length=0)
    ax.yaxis.grid(True, color=GRID, linewidth=1.0)
    if xgrid:
        ax.xaxis.grid(True, color=GRID, linewidth=1.0)
    ax.set_axisbelow(True)


def save(fig, name):
    path = OUT / name
    fig.savefig(path, dpi=170, facecolor=SURFACE, bbox_inches="tight", pad_inches=0.22)
    plt.close(fig)
    print("wrote", path.relative_to(ROOT))


# ---------------------------------------------------------------------------
# 图1：三候选排查证据卡（定性排查矩阵，文字卡片 + 判定徽章）
# ---------------------------------------------------------------------------
def fig_candidates(candidates, summary):
    W, H = 13.4, 9.2
    fig = plt.figure(figsize=(W, H))
    fig.patch.set_facecolor(SURFACE)
    ax = fig.add_axes([0.02, 0.02, 0.96, 0.96])
    ax.set_xlim(0, 100)
    ax.set_ylim(0, 100)
    ax.axis("off")
    ptx = W * 72 * 0.96 / 100
    pty = H * 72 * 0.96 / 100

    ax.text(3, 98.6, "三个候选挨个摆开测：两个排除，一个确认",
            fontsize=20, fontweight="bold", color=INK, va="top", zorder=6)
    ax.text(3, 94.2,
            "证据来自仓库真实 Go 代码路径（internal/perm 状态机、internal/loccold 缓存裁决）"
            "与 4000 次确定性回放（种子 20261206）；毫秒级以下开销为 2 万次真实微基准",
            fontsize=11.5, color=INK2, va="top", zorder=6)

    verdict_style = {
        "excluded": (GRAY, WHITE, "×"),
        "excluded_root": (YELLOW, INK, "×"),
        "confirmed": (RED, WHITE, "✓"),
    }

    top0, card_h, gap = 90.5, 27.0, 2.4
    for i, c in enumerate(candidates):
        top = top0 - i * (card_h + gap)
        bot = top - card_h
        vcol, vtxt, glyph = verdict_style[c["verdict"]]

        ax.add_patch(Rectangle((2, bot), 96, card_h, facecolor=WHITE,
                               edgecolor=GRID, linewidth=1.3, zorder=1))
        ax.add_patch(Rectangle((2, bot), 1.5, card_h, facecolor=vcol,
                               edgecolor="none", zorder=2))

        # 标题
        ax.text(5.8, top - 4.2, c["name"], fontsize=15, fontweight="bold",
                color=INK, va="center", zorder=6)

        # 判定徽章（右对齐于卡片右缘）
        label = f"{glyph}  {c['verdict_label']}"
        bw = text_w_units(label, 12.5, ptx) + 3.4
        bh = 4.6
        bx = 97.0 - bw
        cy = top - 4.2
        ax.add_patch(FancyBboxPatch((bx, cy - bh / 2), bw, bh,
                                    boxstyle="round,pad=0.15,rounding_size=1.4",
                                    facecolor=vcol, edgecolor="none", zorder=4))
        ax.text(bx + bw / 2, cy, label, fontsize=12.5, fontweight="bold",
                color=vtxt, ha="center", va="center", zorder=6)

        # 三段正文（自动按显示宽度折行）
        y = top - 8.6
        y = draw_paragraph(ax, 5.8, y, "假设：" + c["hypothesis"], 168, 10.2, INK2, pty) - 1.1
        y = draw_paragraph(ax, 5.8, y, "实验：" + c["experiment"], 168, 10.2, INK2, pty) - 1.1
        draw_paragraph(ax, 5.8, y, "证据：" + c["evidence"], 168, 10.4, INK, pty, weight="normal")

    save(fig, "fig1_candidates.png")


# ---------------------------------------------------------------------------
# 图2：年龄上界 ↔ 首屏耗时 / 位置误差（双面板小多图，共享 x，禁止双轴）
# ---------------------------------------------------------------------------
def fig_tradeoff(sweep, window, summary):
    caps = [r["cap_s"] / 60 for r in sweep]
    lat = [r["mean_latency_s"] for r in sweep]
    env = [r["envelope_err_m"] for r in sweep]
    p95 = [r["p95_err_m"] for r in sweep]
    tlo = window["t_lo_ms"] / 1000 / 60
    thi = window["t_hi_ms"] / 1000 / 60
    leg = summary["params"]["legacy_max_age_s"] / 60
    inc = summary["params"]["incident_cache_age_s"] / 60
    rec = window["recommended_cap_ms"] / 1000 / 60
    inc_lat = next(r["mean_latency_s"] for r in sweep if abs(r["cap_s"] - 1920) < 1)
    inc_env = next(r["envelope_err_m"] for r in sweep if abs(r["cap_s"] - 1920) < 1)
    rec_env = window["rec_envelope_err_m"]

    fig, (axL, axR) = plt.subplots(1, 2, figsize=(13.4, 5.3), sharex=True)
    fig.suptitle("可接受年龄上界 T 的权衡：T 越大首屏越快，但位置误差越大",
                 fontsize=17, fontweight="bold", color=INK, y=0.985)

    for ax in (axL, axR):
        ax.axvspan(tlo, thi, color=BLUE, alpha=0.07, zorder=0)
        ax.axvline(tlo, color=BLUE, ls="--", lw=1.2, alpha=0.9, zorder=2)
        ax.axvline(leg, color=GRAY, ls="--", lw=1.2, alpha=0.85, zorder=2)
        ax.axvline(rec, color=AQUA, ls="--", lw=1.2, alpha=0.9, zorder=2)
        ax.axvline(thi, color=ORANGE, ls="--", lw=1.2, alpha=0.9, zorder=2)

    # ---- 左：耗时 ----
    line_lat, = axL.plot(caps, lat, color=BLUE, lw=2.6, marker="o", ms=5.5,
                         mfc=SURFACE, mec=BLUE, mew=1.8, zorder=3,
                         label="队列平均首屏耗时")
    axL.axhline(8.0, color=RED_S, ls="--", lw=1.6, zorder=1)
    axL.text(0.8, 8.22, "冷定位基线 8.0s（事故实测）", color=RED, fontsize=10, va="bottom")
    axL.axhline(window["target_latency_s"], color=INK2, ls=":", lw=1.7, zorder=1)
    axL.text(89.5, window["target_latency_s"] + 0.10, "3× 提速目标 2.67s",
             color=INK2, fontsize=10, ha="right", va="bottom")

    axL.scatter([tlo], [window["t_lo_latency_s"]], s=85, color=BLUE, zorder=6,
                edgecolor="white", linewidth=1.6)
    axL.annotate(f"反解下界 T_lo≈{tlo:.1f}min\n交点 L=2.67s（恰好 3×）",
                 xy=(tlo, 2.667), xytext=(tlo - 16.5, 5.0), fontsize=10, color=INK,
                 arrowprops=dict(arrowstyle="-", color=MUTED, lw=1.1),
                 bbox=dict(boxstyle="round,pad=0.32", fc=WHITE, ec=GRID, lw=0.9))

    axL.scatter([inc], [inc_lat], marker="D", s=105, color=RED, zorder=6,
                edgecolor="white", linewidth=1.4)
    axL.annotate(f"事故缓存 {inc:.0f}min（1920s）\n该 cap 下队列均值 {inc_lat:.2f}s",
                 xy=(inc, inc_lat), xytext=(41.5, 6.2), fontsize=9.8, color=INK,
                 arrowprops=dict(arrowstyle="-", color=RED, lw=1.0, alpha=0.7),
                 bbox=dict(boxstyle="round,pad=0.32", fc=WHITE, ec=GRID, lw=0.9))

    axL.set_ylim(0, 9.4)
    axL.set_ylabel("平均首屏耗时（秒）", fontsize=12, color=INK2)
    axL.set_title("速度侧：年龄上界越大 → 首屏越快（命中率上升）",
                  fontsize=13, color=INK, pad=10)
    axL.legend(handles=[line_lat], loc="upper right", frameon=False, fontsize=10.5)
    style_ax(axL)

    # ---- 右：误差 ----
    line_env, = axR.plot(caps, env, color=ORANGE, lw=2.6, marker="o", ms=5.5,
                         mfc=SURFACE, mec=ORANGE, mew=1.8, zorder=3,
                         label="偏差 p95 包络 E(T)=50+0.25T")
    line_p95, = axR.plot(caps, p95, color=ORANGE_LT, lw=1.7, ls="--", zorder=2,
                         label="队列首屏误差 p95（回放）")
    axR.axhline(600, color=RED, ls="--", lw=1.7, zorder=1)
    axR.text(0.8, 622, "允许位置偏差预算 600m", color=RED, fontsize=10, va="bottom")

    axR.scatter([thi], [600], s=90, color=ORANGE, zorder=6, edgecolor="white", linewidth=1.6)
    axR.annotate(f"反解上界 T_hi={thi:.1f}min\nE(T_hi)=600m",
                 xy=(thi, 600), xytext=(42.0, 1120), fontsize=10, color=INK,
                 arrowprops=dict(arrowstyle="-", color=MUTED, lw=1.1),
                 bbox=dict(boxstyle="round,pad=0.32", fc=WHITE, ec=GRID, lw=0.9))

    axR.scatter([inc], [inc_env], marker="D", s=105, color=RED, zorder=6,
                edgecolor="white", linewidth=1.4)
    axR.annotate(f"事故缓存偏差≈{inc_env:.0f}m\n（几百米，仍在 600m 预算内）",
                 xy=(inc, inc_env), xytext=(15.0, 880), fontsize=9.8, color=INK,
                 arrowprops=dict(arrowstyle="-", color=RED, lw=1.0, alpha=0.7),
                 bbox=dict(boxstyle="round,pad=0.32", fc=WHITE, ec=GRID, lw=0.9))
    axR.scatter([rec], [rec_env], s=75, color=AQUA, zorder=6, edgecolor="white", linewidth=1.4)

    axR.set_ylim(0, 1520)
    axR.set_ylabel("首屏位置偏差（米）", fontsize=12, color=INK2)
    axR.set_title("误差侧：年龄上界越大 → 偏差越大（漂移累积）",
                  fontsize=13, color=INK, pad=10)
    axR.legend(handles=[line_env, line_p95], loc="upper left", frameon=False, fontsize=10)
    style_ax(axR)

    for ax in (axL, axR):
        ax.set_xlim(0, 90)
        ax.set_xticks(range(0, 91, 10))
    fig.supxlabel("缓存可接受年龄上界 T（分钟）　|　蓝阴影=可用区间 [T_lo≈19.3, T_hi≈36.7]　"
                  "虚线：蓝=T_lo 灰=旧TTL 30min 绿=推荐 T*=35min 橙=T_hi",
                  fontsize=10.8, color=INK2, y=0.012)
    fig.tight_layout(rect=[0, 0.055, 1, 0.95])
    save(fig, "fig2_tradeoff.png")


# ---------------------------------------------------------------------------
# 图3：反解可用年龄区间（公式卡 + 数轴 + 图例 + 结论）
# ---------------------------------------------------------------------------
def fig_window(window, summary):
    W, H = 12.8, 7.6
    fig = plt.figure(figsize=(W, H))
    fig.patch.set_facecolor(SURFACE)
    ax = fig.add_axes([0.03, 0.03, 0.94, 0.94])
    ax.set_xlim(0, 100)
    ax.set_ylim(0, 100)
    ax.axis("off")
    ptx = W * 72 * 0.94 / 100
    pty = H * 72 * 0.94 / 100

    tlo = window["t_lo_ms"] / 1000 / 60
    thi = window["t_hi_ms"] / 1000 / 60
    leg = summary["params"]["legacy_max_age_s"] / 60
    inc = summary["params"]["incident_cache_age_s"] / 60
    rec = window["recommended_cap_ms"] / 1000 / 60

    ax.text(3, 98.2, "缓存位置的可用年龄区间：下界由冷启动耗时反解，上界由位置偏差预算反解",
            fontsize=18, fontweight="bold", color=INK, va="top", zorder=6)

    # 两张公式卡
    ax.add_patch(FancyBboxPatch((3, 79), 45, 11.5, boxstyle="round,pad=0.2,rounding_size=1.2",
                                facecolor=BLUE_CARD, edgecolor=BLUE, lw=1.4, zorder=1))
    ax.text(5.5, 87.6, f"速度侧下界 T_lo ≈ {tlo:.1f} min（{window['t_lo_ms']//1000:.0f}s）",
            fontsize=13.5, fontweight="bold", color=BLUE, va="center", zorder=6)
    draw_paragraph(ax, 5.5, 84.8,
                   "速度约束：在回放曲线 L(T) 上求交点，\n"
                   "令 L(T_lo)=t_cold/3=8.0/3=2.67s（命中率 70.5%）。",
                   60, 10.5, INK2, pty)

    ax.add_patch(FancyBboxPatch((52, 79), 45, 11.5, boxstyle="round,pad=0.2,rounding_size=1.2",
                                facecolor=ORANGE_CARD, edgecolor=ORANGE, lw=1.4, zorder=1))
    ax.text(54.5, 87.6, f"误差侧上界 T_hi = {thi:.1f} min（{window['t_hi_ms']//1000:.0f}s）",
            fontsize=13.5, fontweight="bold", color=ORANGE, va="center", zorder=6)
    draw_paragraph(ax, 54.5, 84.8,
                   "误差约束：E(T)=σ0+v·T=50+0.25T（米），\n"
                   "令 E(T_hi)=600m ⇒ T_hi=(600−50)/0.25=2200s≈36.7min。",
                   60, 10.5, INK2, pty)

    # 数轴（分钟映射到 x 单位）
    def X(m):
        return 5 + m / 47.0 * 90.0

    y = 60.0
    ax.plot([X(0), X(47)], [y, y], color=GRID, lw=18, solid_capstyle="round", zorder=1)
    ax.plot([X(tlo), X(thi)], [y, y], color=BLUE, lw=18, solid_capstyle="round", alpha=0.95, zorder=2)
    ax.text(X((tlo + thi) / 2), 54.6,
            f"可用年龄区间  [T_lo, T_hi] ≈ [{tlo:.1f}, {thi:.1f}] min",
            fontsize=12.5, fontweight="bold", color=BLUE, ha="center", va="center", zorder=3)

    markers = [
        (tlo, BLUE, "o", 210, f"{tlo:.1f}"),
        (leg, GRAY, "o", 170, f"{leg:.0f}"),
        (inc, RED, "D", 190, f"{inc:.0f}"),
        (rec, AQUA, "o", 190, f"{rec:.0f}"),
        (thi, ORANGE, "o", 210, f"{thi:.1f}"),
    ]
    for m, col, mk, s, lab in markers:
        ax.scatter([X(m)], [y], marker=mk, s=s, color=col, zorder=5,
                   edgecolor=WHITE, linewidth=2.0)
        ax.text(X(m), y + 3.0, lab, fontsize=12, fontweight="bold", color=col,
                ha="center", va="bottom", zorder=6)

    # 图例说明行
    entries = [
        (BLUE, f"T_lo = {window['t_lo_ms']//1000:.0f}s ≈ {tlo:.1f}min：速度 SLO 反解（冷启动 8.0s、目标 3× → 首屏 ≤2.67s）"),
        (GRAY, f"现行固定 TTL = {leg:.0f}min（1800s）：事故缓存 {inc:.0f}min（1920s）恰好越过此线被直接丢弃"),
        (RED, f"事故缓存年龄 = {inc:.0f}min：估算 p95 偏差约 530m，落在 600m 预算内 → 新策略应接受"),
        (AQUA, f"推荐工作点 T* = {rec:.0f}min（2100s，不超过 T_hi 的 5 分钟网格）：队列命中率 {window['rec_hit_rate']*100:.1f}%，均值 {window['rec_latency_s']:.2f}s"),
        (ORANGE, f"T_hi = {window['t_hi_ms']//1000:.0f}s ≈ {thi:.1f}min：600m 偏差预算的解析上界（推荐点包络误差 {window['rec_envelope_err_m']:.0f}m）"),
    ]
    for i, (col, txt) in enumerate(entries):
        yy = 47.0 - i * 6.6
        ax.add_patch(Circle((4.6, yy), 1.05, color=col, zorder=4))
        ax.text(7.4, yy, txt, fontsize=11.2, color=INK, va="center", zorder=6)

    draw_paragraph(ax, 3, 16.5,
                   "落地含义：把固定 30 分钟硬阈值换成「误差预算准入」（按 E(a)=50+0.25a 判定，"
                   "等效年龄上限 T_hi≈37min、推荐取 T*=35min）。事故的 32min 缓存落在区间内，"
                   "新策略接受后首屏回到 0.4s；区间内任一取值都同时满足队列平均首屏 ≤2.67s（≥3×）"
                   "与 p95 位置偏差 ≤600m——提速与误差的取舍被收敛成一个可配置窗口，而非一刀切。",
                   175, 10.8, INK2, pty, leading=1.6)

    save(fig, "fig3_window.png")


# ---------------------------------------------------------------------------
# 图4：提速对比
# ---------------------------------------------------------------------------
def fig_speedup(window, summary):
    fig, (axL, axR) = plt.subplots(1, 2, figsize=(12.8, 5.5),
                                   gridspec_kw={"width_ratios": [1, 1.35]})
    fig.suptitle("缓存命中的提速：事故单例关键路径 20×，队列窗口口径稳定 3×",
                 fontsize=16, fontweight="bold", color=INK, y=0.98)

    # 左：事故单例
    v_old = summary["incident"]["legacy_first_screen_s"]
    v_hit = summary["incident"]["tuned_first_screen_s"]
    axL.bar([0, 1], [v_old, v_hit], width=0.56, color=[RED_S, AQUA], zorder=3)
    left_tags = [f"{v_old:.2f} s", f"{v_hit:.2f} s  ·  关键路径 ≈ {v_old/v_hit:.0f}×"]
    for x, v, tag in zip([0, 1], [v_old, v_hit], left_tags):
        axL.text(x, v + 0.18, tag, ha="center", fontsize=13.5, fontweight="bold", color=INK)
    axL.set_xticks([0, 1])
    axL.set_xticklabels(["旧策略：超龄丢弃\n→ 同步等冷 GNSS", "调优：预算内接受\n→ 缓存直接首屏"],
                         fontsize=10.5)
    axL.set_ylim(0, 9.4)
    axL.set_ylabel("首屏耗时（秒）", fontsize=12, color=INK2)
    axL.set_title("事故会话复现（同一条 1920s 缓存，单次）", fontsize=13, color=INK, pad=10)
    style_ax(axL)

    # 右：队列口径
    vals = [8.0, window["t_lo_latency_s"], window["rec_latency_s"]]
    labels = ["冷定位基线\n缓存不可用", "窗口下界 T_lo\n1158s 反解点", "推荐 T*=2100s\n4000 次回放均值"]
    cols = [RED_S, AQUA, AQUA_DK]
    axR.bar(range(3), vals, width=0.6, color=cols, zorder=3)
    for i, v in enumerate(vals):
        ratio = 8.0 / v
        tag = f"{v:.2f} s" if i == 0 else f"{v:.2f} s  ·  {ratio:.1f}×"
        axR.text(i, v + 0.18, tag, ha="center", fontsize=13, fontweight="bold", color=INK)
    axR.set_xticks(range(3))
    axR.set_xticklabels(labels, fontsize=10.5)
    axR.set_ylim(0, 9.4)
    axR.set_ylabel("队列平均首屏耗时（秒）", fontsize=12, color=INK2)
    axR.set_title("4000 次冷启动队列（种子 20261206）", fontsize=13, color=INK, pad=10)
    style_ax(axR)

    fig.tight_layout(rect=[0, 0.02, 1, 0.94])
    save(fig, "fig4_speedup.png")


# ---------------------------------------------------------------------------
# 图5：事故时间线
# ---------------------------------------------------------------------------
def fig_timeline(summary):
    comp = summary["timeline_components"]
    role_color = {"init": BLUE, "gnss": ORANGE, "cache": AQUA, "paint": GRAY}
    role_name = {"init": "进程/模块初始化", "gnss": "GNSS 冷启动搜星",
                 "cache": "缓存读取+裁决", "paint": "首屏渲染"}

    fig, ax = plt.subplots(figsize=(12.8, 5.0))
    fig.patch.set_facecolor(SURFACE)
    ax.set_facecolor(SURFACE)

    lanes = [("legacy_miss", 1.0), ("cache_hit", 0.0)]
    for key, y in lanes:
        t = 0.0
        total = 0.0
        for seg in comp[key]:
            s = seg["s"]
            ax.barh(y, s, left=t, height=0.42, color=role_color[seg["role"]],
                    edgecolor=SURFACE, linewidth=1.6, zorder=3)
            if s >= 0.6:
                ax.text(t + s / 2, y, f"{seg['label']} {s:.2f}s", ha="center", va="center",
                        fontsize=10.5, color=WHITE, fontweight="bold", zorder=4)
            t += s
            total = t
        col = RED if key == "legacy_miss" else AQUA
        ax.scatter([total], [y], marker="D", s=180, color=col, zorder=6,
                   edgecolor=WHITE, linewidth=1.8)
        ax.text(total + 0.12, y + 0.34, f"首屏 {total:.2f}s", fontsize=13,
                fontweight="bold", color=col, va="bottom")
        ax.set_yticks([1.0, 0.0])
        ax.set_yticklabels(["旧策略（缓存丢弃）", "调优（缓存命中）"], fontsize=12, color=INK)

    # 调优车道的后台刷新
    ax.barh(-0.42, 7.75, left=0.25, height=0.16, facecolor="none",
            edgecolor=ORANGE, ls="--", lw=1.6, zorder=2)
    ax.text(4.1, -0.42, "后台同时冷启动定位，约 8s 返回新鲜点并静默替换缓存坐标",
            fontsize=10.2, color=ORANGE, va="center", ha="center")

    ax.set_xlim(0, 9.6)
    ax.set_ylim(-0.85, 1.75)
    ax.set_xticks(range(0, 10))
    ax.set_xlabel("启动后时间（秒）", fontsize=12, color=INK2)
    style_ax(ax, xgrid=True)
    ax.yaxis.grid(False)

    handles = [Patch(facecolor=role_color[r], label=role_name[r]) for r in ("init", "gnss", "cache", "paint")]
    ax.legend(handles=handles, loc="upper center", bbox_to_anchor=(0.5, 1.24),
              ncol=4, frameon=False, fontsize=10.5)
    fig.suptitle("事故时间线：8 秒花在等卫星，而缓存本可在 0.4 秒给出首屏坐标",
                 fontsize=16.5, fontweight="bold", color=INK, y=1.03)
    fig.text(0.5, -0.02,
             "注：缓存写入于本次启动前 1920s（32 分钟）；图中 t=0 为进程冷启动时刻。"
             "秒级组件为标定模型，Go 侧裁决/权限门控为微秒级真实测量（见 candidates.json）。",
             ha="center", fontsize=9.8, color=MUTED)
    fig.tight_layout(rect=[0, 0.03, 1, 0.93])
    save(fig, "fig5_timeline.png")


def main():
    summary, window, candidates, sweep = load()
    fig_candidates(candidates, summary)
    fig_tradeoff(sweep, window, summary)
    fig_window(window, summary)
    fig_speedup(window, summary)
    fig_timeline(summary)
    print("all charts written to", OUT)


if __name__ == "__main__":
    main()
