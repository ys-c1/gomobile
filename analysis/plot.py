#!/usr/bin/env python3
"""由 artifacts/data/readsync.json 生成已读同步对照实验图（浅色主题）。

输入：artifacts/data/readsync.json（go run ./cmd/readsyncexp 生成）
输出：artifacts/charts/readsync1_versions.png  两版摊开：重复率 + 1000 次点击去向
      artifacts/charts/readsync2_delta.png     差值核对：重复点击 vs 拉取耗时 / 成本对账
      artifacts/charts/readsync3_latency.png   拉取耗时采样分布

运行：go run ./cmd/readsyncexp && python3 analysis/plot.py
调色板为 dataviz 参考默认浅色板，已通过 validate_palette.js（light）。
"""
import json
from pathlib import Path

import matplotlib
matplotlib.use("Agg")
import matplotlib.pyplot as plt
from matplotlib import font_manager
from matplotlib.lines import Line2D

ROOT = Path(__file__).resolve().parents[1]
DATA = ROOT / "artifacts" / "data"
OUT = ROOT / "artifacts" / "charts"
OUT.mkdir(parents=True, exist_ok=True)

# 中文字体：本机 Noto Sans CJK SC
_REG = Path("/home/ys/.local/share/fonts/NotoSansCJKsc-Regular.ttf")
if _REG.exists():
    font_manager.fontManager.addfont(str(_REG))
plt.rcParams["font.sans-serif"] = ["Noto Sans CJK SC", "Noto Sans CJK JP", "DejaVu Sans"]
plt.rcParams["font.family"] = "sans-serif"
plt.rcParams["axes.unicode_minus"] = False

# dataviz 参考调色板（light，surface #fcfcfb）
SURFACE = "#fcfcfb"
INK = "#0b0b0b"
INK2 = "#52514e"
MUTED = "#898781"
GRID = "#e1e0d9"
AXIS = "#c3c2b7"
BLUE = "#2a78d6"    # 正常状态前进 / 拉取
ORANGE = "#eb6834"  # 重复阅读（浪费）
AQUA = "#1baf7a"    # 同步后幂等吸收 / 本机快路径
YELLOW = "#eda100"
GRAY = "#898781"


def style_ax(ax):
    ax.set_facecolor(SURFACE)
    for side in ("top", "right"):
        ax.spines[side].set_visible(False)
    for side in ("left", "bottom"):
        ax.spines[side].set_color(AXIS)
        ax.spines[side].set_linewidth(1)
    ax.tick_params(colors=INK2, labelsize=9.5, length=3, width=1)
    ax.grid(axis="y", color=GRID, linewidth=0.8, zorder=0)
    ax.set_axisbelow(True)


def figure(w=11.2, h=4.9):
    # 只建画布：多面板图各自 add_subplot，避免残留默认 0~1 坐标轴。
    fig = plt.figure(figsize=(w, h), dpi=180)
    fig.patch.set_facecolor(SURFACE)
    return fig


def title_block(fig, main, sub):
    fig.text(0.012, 0.965, main, color=INK, fontsize=15, fontweight="bold", ha="left", va="top")
    fig.text(0.012, 0.918, sub, color=INK2, fontsize=9.5, ha="left", va="top")


def save(fig, name):
    fig.savefig(OUT / name, facecolor=SURFACE, bbox_inches="tight")
    plt.close(fig)
    print("wrote", OUT / name)


def load():
    return json.loads((DATA / "readsync.json").read_text(encoding="utf-8"))


def fig1(d):
    """两版摊开：左=重复阅读率；右=同一批 1000 次点击的去向堆叠条。"""
    no, sy, cal = d["noSync"], d["sync"], d["calibration"]
    fig = figure(11.4, 5.0)
    fig.subplots_adjust(left=0.07, right=0.985, top=0.80, bottom=0.16, wspace=0.32)
    ax1 = fig.add_subplot(1, 2, 1)
    ax2 = fig.add_subplot(1, 2, 2)
    title_block(fig, "两版摊开：同一批轨迹，重复阅读 31% → 0",
                f"标定 {cal['totalClicks']} 次点击 = {cal['repeatNotifications']} 条双设备重复 + "
                f"{cal['singleNotifications']} 条单读 + {cal['unreadNotifications']} 条未读")

    # 左：重复阅读率
    labels = ["不同步\n（仅本机已读）", "同步\n（服务端+按设备拉取）"]
    rates = [no["repeatReadRate"] * 100, sy["repeatReadRate"] * 100]
    colors = [ORANGE, AQUA]
    bars = ax1.bar(labels, rates, width=0.5, color=colors, edgecolor=SURFACE, linewidth=2, zorder=3)
    style_ax(ax1)
    ax1.set_ylabel("跨设备重复阅读占比（%）", color=INK2, fontsize=10)
    ax1.set_ylim(0, 40)
    ax1.grid(axis="x", visible=False)
    ax1.axhline(31, color=MUTED, linestyle="--", linewidth=1.2, zorder=2)
    ax1.text(1.42, 31.6, "题给观测 31%", color=MUTED, fontsize=8.5, ha="right", va="bottom")
    for b, v, extra in zip(bars, rates, ["310/1000 次", "0/1000 次"]):
        if v > 5:
            ax1.text(b.get_x() + b.get_width() / 2, v + 0.8, f"{v:.1f}%",
                     ha="center", va="bottom", color=INK, fontsize=13, fontweight="bold")
            ax1.text(b.get_x() + b.get_width() / 2, v - 3.4, extra,
                     ha="center", va="top", color="white", fontsize=9)
        else:
            ax1.text(b.get_x() + b.get_width() / 2, 1.2, f"{v:.1f}%（{extra}）",
                     ha="center", va="bottom", color=INK, fontsize=12, fontweight="bold")

    # 右：1000 次点击去向，两条水平堆叠
    style_ax(ax2)
    ax2.grid(axis="x", color=GRID, linewidth=0.8, zorder=0)
    ax2.grid(axis="y", visible=False)
    rows = [
        ("不同步", 1, no["stateChangedClicks"] - no["repeatReads"], no["repeatReads"], ORANGE,
         "首次/本机已读", "重复阅读"),
        ("同步", 0, sy["stateChangedClicks"], sy["duplicateClicks"], AQUA,
         "状态前进", "重复点击被幂等吸收"),
    ]
    h = 0.42
    for name, y, first, repeat, rep_color, first_label, rep_label in rows:
        ax2.barh(y, first, height=h, color=BLUE, edgecolor=SURFACE, linewidth=2, zorder=3)
        ax2.barh(y, repeat, left=first, height=h, color=rep_color, edgecolor=SURFACE, linewidth=2, zorder=3)
        ax2.text(first / 2, y, f"{first}\n{first_label}", ha="center", va="center",
                 color="white", fontsize=9, fontweight="bold")
        # 310 段内只放数字；含义放到条外右侧，用墨色文字保证对比度。
        ax2.text(first + repeat / 2, y, f"{repeat}", ha="center", va="center",
                 color="white", fontsize=12, fontweight="bold")
        ax2.text(first + repeat + 14, y, rep_label, ha="left", va="center",
                 color=INK, fontsize=9.5)
    ax2.set_yticks([1, 0])
    ax2.set_yticklabels(["不同步", "同步"], color=INK, fontsize=11)
    ax2.set_xlim(0, 1230)
    ax2.set_xticks([0, 200, 400, 600, 800, 1000])
    ax2.set_xlabel("同一批 1000 次点击事件的去向（次）", color=INK2, fontsize=10)
    ax2.set_ylim(-0.6, 1.6)

    handles = [
        Line2D([0], [0], marker="s", color="none", markerfacecolor=BLUE, markersize=11, label="首次已读 / 状态前进（690）"),
        Line2D([0], [0], marker="s", color="none", markerfacecolor=ORANGE, markersize=11, label="跨设备重复阅读（310，用户浪费）"),
        Line2D([0], [0], marker="s", color="none", markerfacecolor=AQUA, markersize=11, label="重复点击本机幂等吸收（310，零回执）"),
    ]
    fig.legend(handles=handles, loc="lower center", ncol=3, frameon=False,
               fontsize=9.5, bbox_to_anchor=(0.5, 0.005), labelcolor=INK)
    save(fig, "readsync1_versions.png")


def _log_ms_ticks(ax):
    ticks = [1e-4, 1e-3, 1e-2, 1e-1, 1, 10, 100]
    labels = ["0.1µs", "1µs", "10µs", "0.1ms", "1ms", "10ms", "100ms"]
    ax.set_yticks(ticks)
    ax.set_yticklabels(labels, color=INK2, fontsize=9)


def fig2(d):
    """差值核对：左=单次操作耗时对数对比；右=成本对账对数条形。"""
    q, lp, db, cm = d["reconciliation"], d["latencyProbe"], d["dupClickBench"], d["costModel"]
    fig = figure(11.8, 5.0)
    fig.subplots_adjust(left=0.075, right=0.975, top=0.80, bottom=0.13, wspace=0.42)
    ax1 = fig.add_subplot(1, 2, 1)
    ax2 = fig.add_subplot(1, 2, 2)
    title_block(fig, "核对差值：重复点击 ≈ 0.1µs 级，拉取 ≈ 10ms 级",
                f"比值约 {q['latencyGapRatio']:,.0f}×（拉取 p50 ÷ 重复点击本机路径），单次绝对差 ≈ {q['latencyGapMs']:.2f} ms；"
                f"重复点击走本机幂等路径，不发网络、不写队列（{db['iterations']:,} 次循环微基准）")

    # 左：单次耗时（ms，对数轴）
    dup_ms = db["dupClickNsPerOp"] / 1e6
    cats = ["重复点击\n本机幂等", "Pull p50", "Pull p95"]
    vals = [dup_ms, lp["pullP50Ms"], lp["pullP95Ms"]]
    cols = [AQUA, BLUE, BLUE]
    bars = ax1.bar(cats, vals, width=0.52, color=cols, edgecolor=SURFACE, linewidth=2, zorder=3)
    ax1.set_yscale("log")
    _log_ms_ticks(ax1)
    ax1.tick_params(axis="y", which="minor", length=0)
    ax1.set_ylim(5e-5, 200)
    ax1.set_ylabel("单次处理耗时（毫秒，对数轴）", color=INK2, fontsize=10)
    style_ax(ax1)
    ax1.tick_params(axis="y", which="minor", length=0)
    ax1.grid(axis="x", visible=False)
    labels = [f"≈{db['dupClickNsPerOp']:.0f} ns", f"{lp['pullP50Ms']:.2f} ms", f"{lp['pullP95Ms']:.2f} ms"]
    for b, v, lab in zip(bars, vals, labels):
        ax1.text(b.get_x() + b.get_width() / 2, v * 1.4, lab, ha="center", va="bottom",
                 color=INK, fontsize=10.5, fontweight="bold")

    # 右：成本对账（ms，对数横轴）
    items = [
        ("重复阅读浪费", q["wastedRepeatMs"], ORANGE, f"{q['wastedRepeatMs']:,.0f} ms（310 次 × {cm['perRepeatHandlingMs']:.0f}ms 假设）"),
        ("同步传输成本", q["modeledTransportMs"], BLUE, f"{q['modeledTransportMs']:,.0f} ms（{q['pullCallsSync']} pull + {q['postCallsSync']} post × 探针均值）"),
        ("重复点击成本", q["dupClickCostMs"], AQUA, f"{q['dupClickCostMs']:.3f} ms（310 次 × {db['dupClickNsPerOp']:.0f} ns）"),
    ]
    ys = list(range(len(items)))[::-1]
    for y, (name, v, col, lab) in zip(ys, items):
        ax2.barh(y, v, height=0.5, color=col, edgecolor=SURFACE, linewidth=2, zorder=3)
        ax2.text(v * 1.18, y, lab, va="center", ha="left", color=INK, fontsize=9)
    ax2.set_yticks(ys)
    ax2.set_yticklabels([it[0] for it in items], color=INK, fontsize=10.5)
    ax2.set_xscale("log")
    ax2.set_xticks([1e-2, 1, 1e2, 1e4, 1e6])
    ax2.set_xticklabels(["0.01ms", "1ms", "100ms", "10s", "1000s"], color=INK2, fontsize=9)
    ax2.tick_params(axis="x", which="minor", length=0)
    ax2.set_xlim(1e-2, 4e6)
    ax2.set_xlabel("累计成本（毫秒，对数轴）", color=INK2, fontsize=10)
    style_ax(ax2)
    ax2.tick_params(axis="x", which="minor", length=0)
    ax2.grid(axis="y", visible=False)
    ax2.text(0.02, 0.985, f"同步净省 ≈ {q['netSavingMs']:,.0f} ms ≈ {q['netSavingMs']/60000:.1f} 分钟 / 标定窗口",
             transform=ax2.transAxes, ha="left", va="top", color=AQUA, fontsize=11, fontweight="bold",
             bbox=dict(boxstyle="round,pad=0.4", facecolor=SURFACE, edgecolor=AQUA, linewidth=1.0))
    save(fig, "readsync2_delta.png")


def fig3(d):
    """拉取耗时采样分布直方图 + p50/p95 标记。"""
    lp = d["latencyProbe"]
    xs = lp["pullSamplesMs"]
    fig = figure(9.2, 4.7)
    fig.subplots_adjust(left=0.09, right=0.97, top=0.80, bottom=0.13)
    ax = fig.add_subplot(1, 1, 1)
    title_block(fig, "拉取耗时实测分布：30 次增量 Pull",
                "内存服务端注入 8~11ms 抖动延迟；耗时含服务端状态合并与版本日志扫描")
    bins = [8.5, 9.5, 10.5, 11.5, 12.5, 13.0]
    ax.hist(xs, bins=bins, color=BLUE, edgecolor=SURFACE, linewidth=2, zorder=3)
    style_ax(ax)
    ax.set_xlabel("单次 Pull 耗时（ms）", color=INK2, fontsize=10)
    ax.set_ylabel("采样次数", color=INK2, fontsize=10)
    ax.set_ylim(0, 12)
    for val, lab, col, ls in [(lp["pullP50Ms"], f"p50 {lp['pullP50Ms']:.2f}ms", INK, "-"),
                              (lp["pullP95Ms"], f"p95 {lp['pullP95Ms']:.2f}ms", ORANGE, "--")]:
        ax.axvline(val, color=col, linestyle=ls, linewidth=1.8, zorder=4)
        ax.text(val + 0.06, ax.get_ylim()[1] * 0.90, lab, rotation=90, ha="left", va="top",
                color=col, fontsize=9.5, fontweight="bold",
                bbox=dict(boxstyle="round,pad=0.25", facecolor=SURFACE, edgecolor="none", alpha=0.92))
    stats = (f"均值 {lp['pullMeanMs']:.2f} ms　p50 {lp['pullP50Ms']:.2f} ms　"
             f"p95 {lp['pullP95Ms']:.2f} ms　最大 {lp['pullMaxMs']:.2f} ms（n={lp['pullSamples']}）")
    ax.text(0.02, 0.97, stats, transform=ax.transAxes, ha="left", va="top",
            color=INK2, fontsize=9.5, zorder=5,
            bbox=dict(boxstyle="round,pad=0.45", facecolor=SURFACE, edgecolor=AXIS, linewidth=0.8))
    save(fig, "readsync3_latency.png")


def main():
    d = load()
    fig1(d)
    fig2(d)
    fig3(d)


if __name__ == "__main__":
    main()
