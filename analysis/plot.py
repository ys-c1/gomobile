#!/usr/bin/env python3
"""由 artifacts/data/scene.json 生成现场还原实验图（浅色主题，dataviz 参考调色板）。

输入：artifacts/data/scene.json
输出：artifacts/charts/scene1_white.png、scene2_ablation.png、scene3_loss.png

运行：go run ./cmd/sceneexp && python3 analysis/plot.py
"""
import json
from pathlib import Path

import matplotlib
matplotlib.use("Agg")
import matplotlib.pyplot as plt
from matplotlib import font_manager
from matplotlib.patches import Rectangle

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

# dataviz 参考调色板（light，surface #fcfcfb），已用 validate_palette.js 校验
SURFACE = "#fcfcfb"
INK = "#0b0b0b"
INK2 = "#52514e"
MUTED = "#898781"
GRID = "#e1e0d9"
AXIS = "#c3c2b7"
BLUE = "#2a78d6"
ORANGE = "#eb6834"
AQUA = "#1baf7a"
YELLOW = "#eda100"
MAGENTA = "#e87ba4"
GRAY = "#898781"


def figure(w=8.4, h=4.6):
    fig, ax = plt.subplots(figsize=(w, h), dpi=180)
    fig.patch.set_facecolor(SURFACE)
    ax.set_facecolor(SURFACE)
    for side in ("top", "right"):
        ax.spines[side].set_visible(False)
    for side in ("left", "bottom"):
        ax.spines[side].set_color(AXIS)
        ax.spines[side].set_linewidth(1)
    ax.tick_params(colors=INK2, labelsize=9, length=3, width=1)
    return fig, ax


def header(ax, main, sub):
    ax.set_title(main, loc="left", color=INK, fontsize=14, pad=22)
    ax.text(0, 1.015, sub, transform=ax.transAxes, color=INK2, fontsize=9.5,
            va="bottom", ha="left")


def save(fig, name):
    fig.savefig(OUT / name, facecolor=SURFACE, bbox_inches="tight")
    plt.close(fig)
    print("wrote", OUT / name)


def load():
    return json.loads((DATA / "scene.json").read_text())


def fig1(d):
    """两版摊开：不还原 → 完整还原，按同一批会话比较四类结果。"""
    base, full = d["baseline"], d["full"]
    sessions = d["sessions"]
    cats = ["白屏", "跳回顶部", "丢关键表单", "返回链不一致"]
    before = [base["white"], base["jumps"], base["formsLost"], base["backMismatch"]]
    after = [full["white"], full["jumps"], full["formsLost"], full["backMismatch"]]

    fig, ax = figure(7.8, 4.2)
    xs = list(range(len(cats)))[::-1]
    # 哑铃：同一项“不还原”与“完整还原”两个端点，连线表示变化。
    for x, b, a in zip(xs, before, after):
        bx, ax_ = b / sessions, a / sessions
        ax.plot([ax_, bx], [x, x], color=AXIS, linewidth=1.2, zorder=2)
        ax.scatter([bx], [x], s=90, color=ORANGE, edgecolor=SURFACE, linewidth=2,
                   zorder=4, label="不还原" if x == xs[0] else None)
        ax.scatter([ax_], [x], s=90, color=BLUE, edgecolor=SURFACE, linewidth=2,
                   zorder=4, label="完整还原" if x == xs[0] else None)
        ax.text(bx + 0.018 if b else bx + 0.025, x + 0.22, f"{b}/{sessions}",
                color=INK2, fontsize=9, ha="left", va="center")
    ax.set_yticks(xs)
    ax.set_yticklabels(cats, fontsize=10, color=INK)
    ax.set_xlim(-0.03, 0.62)
    ax.set_ylim(-0.6, 3.7)
    ax.set_xticks([0, 0.2, 0.4, 0.6])
    ax.set_xlabel("出现该问题的会话占比（共 25 个会话）", color=INK2, fontsize=9)
    ax.xaxis.set_major_formatter(lambda x, _: f"{int(x*100)}%")
    ax.grid(axis="x", color=GRID, linewidth=1)
    ax.set_axisbelow(True)
    ax.legend(loc="upper center", bbox_to_anchor=(0.5, -0.17), ncol=2,
              frameon=False, fontsize=9, labelcolor=INK2, handletextpad=0.4,
              scatterpoints=1)
    header(ax, "还原 vs 不还原：同一批 25 个会话",
           "橙色端 = 不还原；蓝色端均为 0，即完整还原没有这些问题")
    save(fig, "scene1_white.png")


def fig2(d):
    """缺少单个持久化字段时的白屏次数。"""
    abl = d["ablations"]
    sessions = d["sessions"]
    labels = [f"缺{a['label']}" for a in abl]
    whites = [a["white"] for a in abl]
    colors = [ORANGE if w > 0 else GRAY for w in whites]

    fig, ax = figure(8.0, 4.4)
    ypos = list(range(len(labels)))[::-1]
    ax.barh(ypos, [w / sessions for w in whites], height=0.5, color=colors,
            edgecolor=SURFACE, linewidth=2, zorder=3)
    for y, w in zip(ypos, whites):
        if w:
            ax.text(w / sessions + 0.012, y, f"{w}/{sessions}", va="center",
                    ha="left", color=INK2, fontsize=9)
        else:
            ax.text(0.012, y, "0", va="center", ha="left", color=MUTED, fontsize=9)
    ax.set_yticks(ypos)
    ax.set_yticklabels(labels, fontsize=10, color=INK)
    ax.set_xlim(0, 1.16)
    ax.set_xticks([0, 0.25, 0.5, 0.75, 1.0])
    ax.set_xlabel("白屏会话占比", color=INK2, fontsize=9)
    ax.xaxis.set_major_formatter(lambda x, _: f"{int(x*100)}%")
    ax.grid(axis="x", color=GRID, linewidth=1)
    ax.set_axisbelow(True)
    ax.text(0.985, len(labels) - 0.65, "橙色条：会白屏", transform=ax.transData,
            color=INK2, fontsize=9, ha="right", va="center")
    ax.text(0.985, len(labels) - 1.25, "0：页面照常还原，只是状态丢失",
            transform=ax.transData, color=INK2, fontsize=9, ha="right", va="center")
    header(ax, "少存一个字段时，白屏出现几次",
           "每行只去掉一个字段，其余字段照常保存与还原")
    save(fig, "scene2_ablation.png")


def fig3(d):
    """不白屏但现场没还原干净：每个字段各守一类状态。"""
    by = {a["field"]: a for a in d["ablations"]}
    sessions = d["sessions"]
    rows = [
        ("缺滚动位置", "跳回顶部", by["scroll"]["jumps"], BLUE),
        ("缺关键表单", "草稿变空", by["form"]["formsLost"], AQUA),
        ("缺关键参数", "返回链错位", by["key"]["backMismatch"], YELLOW),
        ("缺关键参数", "同类页被并成一份", by["key"]["mergedPairs"], MAGENTA),
    ]
    fig, ax = figure(8.0, 3.8)
    ypos = list(range(len(rows)))[::-1]
    ax.barh(ypos, [r[2] for r in rows],
            height=0.5, color=[r[3] for r in rows], edgecolor=SURFACE,
            linewidth=2, zorder=3)
    for y, r in zip(ypos, rows):
        ax.text(r[2] + 0.4, y, f"{r[2]} 个会话", va="center", ha="left",
                color=INK2, fontsize=9)
    ax.set_yticks(ypos)
    ax.set_yticklabels([f"{r[0]} → {r[1]}" for r in rows], fontsize=10, color=INK)
    ax.set_xlim(0, sessions)
    ax.set_xticks([0, 5, 10, 15, 20, 25])
    ax.set_xlabel("受影响的会话数（共 25 个）", color=INK2, fontsize=9)
    ax.grid(axis="x", color=GRID, linewidth=1)
    ax.set_axisbelow(True)
    header(ax, "不白屏，但现场没还原干净",
           "完整还原这几项都是 0；去掉一个字段就露出一类状态丢失")
    save(fig, "scene3_loss.png")


def main():
    d = load()
    fig1(d)
    fig2(d)
    fig3(d)


if __name__ == "__main__":
    main()
