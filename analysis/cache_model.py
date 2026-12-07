#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
图片缓存策略：缓存比例 r × 清晰度档位 q 的联立可行区间求解。

模型口径（全部参数集中在 PARAMS，可用线上遥测替换后重跑）：
- 一个缓存周期内去重图片池 N 张；每张图每周期平均 m_L 次列表/信息流曝光
  （缩略图即可满足）+ m_D 次详情/放大曝光（需高清档），m = m_L + m_D。
- 现状（对照组）：无本地占位、无降级分辨率、无缓存，每次曝光都拉单档高清
  （大小 b），周期流量 T0 = N·m·b。
- 统一单档策略：所有图片都按同一档位 s(q) 缓存，覆盖率 r；
  流量 T_uni = N·s·[m - r(m-1)]（缓存命中的重复曝光不再走网络，冷取一次），
  存储 S_uni = N·r·s。
- 分层+分流策略（推荐）：全部图片缓存缩略图 a（占位+列表），比例 r 的图片
  额外缓存高清 b（详情/放大）：
      T(r) = N·a + N·b·[m_D - r(m_D-1)]
      S(r) = N·a + N·r·b
- 约束：流量 T <= T_cap = (1-eta)·T0（流量下降 KPI）；
        存储 S <= S_cap（缓存上限）；
        清晰度档位宽度 w >= W_zoom（放大可读），列表档 w >= W_list。

输出：artifacts/data/cache_interval_result.json、若干 CSV、artifacts/charts/*.png
"""

from __future__ import annotations

import csv
import json
from pathlib import Path

import matplotlib

matplotlib.use("Agg")
import matplotlib.pyplot as plt
from matplotlib.lines import Line2D
from matplotlib.patches import Patch
import numpy as np

# ---------------------------------------------------------------- 路径
ROOT = Path(__file__).resolve().parent.parent
ART = ROOT / "artifacts"
DATA = ART / "data"
CHART = ART / "charts"
DATA.mkdir(parents=True, exist_ok=True)
CHART.mkdir(parents=True, exist_ok=True)

# ---------------------------------------------------------------- 配色（dataviz 参考调色板，light surface #fcfcfb）
C_BLUE = "#2a78d6"      # 分类 slot1：流量约束 / 流量曲线
C_ORANGE = "#eb6834"    # 分类 slot2：存储约束 / 存储曲线
C_GREEN = "#0ca30c"     # 状态 good：可行区间
C_RED = "#d03b3b"       # 状态 critical：空区间 / 现状坏结果
C_AMBER = "#eda100"      # 分类 slot4：清晰度不达标但数值可行
C_GRAY = "#898781"      # muted
C_INK = "#0b0b0b"
C_SUB = "#52514e"
C_GRID = "#e1e0d9"
C_AXIS = "#c3c2b7"
C_SURF = "#fcfcfb"

plt.rcParams.update(
    {
        "font.family": "sans-serif",
        "font.sans-serif": ["Noto Sans CJK SC", "DejaVu Sans"],
        "axes.unicode_minus": False,
        "figure.facecolor": C_SURF,
        "axes.facecolor": C_SURF,
        "savefig.facecolor": C_SURF,
        "text.color": C_INK,
        "axes.edgecolor": C_AXIS,
        "axes.labelcolor": C_SUB,
        "xtick.color": C_SUB,
        "ytick.color": C_INK,
        "grid.color": C_GRID,
        "font.size": 11,
    }
)

# ---------------------------------------------------------------- 参数（工程基线假设，需遥测校准）
PARAMS = {
    "N": 800,            # 缓存周期内去重图片池（张）
    "m_L": 2.0,          # 每图每周期列表曝光次数
    "m_D": 3.0,          # 每图每周期详情/放大曝光次数
    "S_cap_MB": 120.0,   # 图片缓存存储上限（MB，十进制 1MB=1e6B）
    "eta_target": 0.50,  # 相对现状的流量下降目标 50%
    "W_list_px": 360,    # 列表/信息流可读所需宽度
    "W_zoom_px": 1280,   # 放大/全屏查看所需宽度（约 390pt×3DPR）
    "blank_control": 0.31,   # 题给：无占位+无降级版本弱网空白页占比 31%
    "retries_control": 5,
    "net_share": {"wifi": 0.50, "cellular": 0.35, "weak": 0.15},
    "note": "S_cap/eta/N/曝光次数为建模基线假设；区间解析式对任意参数成立，见敏感性网格。",
}

TIERS = [
    {"key": "thumb", "name": "缩略图 L0", "w": 360,  "s_mb": 0.024},  # 360w JPEG q72 ≈ 24KB
    {"key": "sd",    "name": "标清 L1",   "w": 720,  "s_mb": 0.080},  # 720w ≈ 80KB
    {"key": "hd",    "name": "高清 L2",   "w": 1280, "s_mb": 0.260},  # 1280w JPEG q80 ≈ 260KB
    {"key": "full",  "name": "原图 L3",   "w": 2560, "s_mb": 0.900},  # 2560w/原图 ≈ 900KB
]

P = PARAMS
N, M_L, M_D = P["N"], P["m_L"], P["m_D"]
M = M_L + M_D
S_CAP = P["S_cap_MB"]
ETA = P["eta_target"]
A = next(t["s_mb"] for t in TIERS if t["key"] == "thumb")
B = next(t["s_mb"] for t in TIERS if t["key"] == "hd")

T0_BASELINE = N * M * B           # 现状单档高清、无缓存总流量
T_CAP = (1.0 - ETA) * T0_BASELINE  # 流量预算


# ---------------------------------------------------------------- 求解
def uniform_traffic(r: float, s_mb: float) -> float:
    """统一单档策略周期流量 MB。"""
    return N * s_mb * (M - r * (M - 1.0))


def uniform_storage(r: float, s_mb: float) -> float:
    return N * r * s_mb


def solve_uniform_tiers() -> list[dict]:
    rows = []
    for t in TIERS:
        s = t["s_mb"]
        ns = N * s
        r_s = min(1.0, S_CAP / ns)                 # 存储上界
        r_t_raw = (M - T_CAP / ns) / (M - 1.0)      # 流量下界（可能 >1 或 <0）
        r_t = max(0.0, r_t_raw)
        r_lo = max(0.0, r_t_raw)
        r_hi = min(1.0, r_s)
        num_ok = r_lo <= r_hi + 1e-12
        clarity_ok = t["w"] >= P["W_zoom_px"]
        rows.append(
            {
                "tier": t["key"],
                "tier_name": t["name"],
                "width_px": t["w"],
                "size_mb": s,
                "clarity_pass_zoom": clarity_ok,
                "r_traffic_lower_raw": round(r_t_raw, 4),
                "r_storage_upper": round(r_s, 4),
                "interval_low": round(min(max(r_lo, 0.0), 1.0), 4),
                "interval_high": round(max(min(r_hi, 1.0), 0.0), 4),
                "numeric_interval_nonempty": bool(num_ok and r_t_raw <= 1.0 + 1e-12),
                "joint_feasible": bool(num_ok and clarity_ok and r_t_raw <= 1.0 + 1e-12),
                "T_at_rT_mb": round(uniform_traffic(min(max(r_t_raw, 0.0), 1.0), s), 1),
                "S_at_rS_mb": round(uniform_storage(r_s, s), 1),
            }
        )
    return rows


def solve_uniform_hd_gap() -> dict:
    """统一高清档：流量下界与存储上界互斥时的缺口两端核对。"""
    s = B
    r_t = (M - T_CAP / (N * s)) / (M - 1.0)   # 0.625
    r_s = S_CAP / (N * s)                     # 0.5769
    e_t = {"r": r_t, "T_mb": uniform_traffic(r_t, s), "S_mb": uniform_storage(r_t, s)}
    e_s = {"r": r_s, "T_mb": uniform_traffic(r_s, s), "S_mb": uniform_storage(r_s, s)}
    return {
        "tier": "hd",
        "r_traffic_bound": round(r_t, 4),
        "r_storage_bound": round(r_s, 4),
        "gap_width": round(r_t - r_s, 4),
        "traffic_endpoint": {k: (round(v, 2) if isinstance(v, float) else v) for k, v in e_t.items()},
        "storage_endpoint": {k: (round(v, 2) if isinstance(v, float) else v) for k, v in e_s.items()},
        "delta_T_mb_between_ends": round(e_t["T_mb"] - e_s["T_mb"], 1),
        "delta_S_mb_between_ends": round(e_t["S_mb"] - e_s["S_mb"], 1),
    }


def tiered_traffic(r: float) -> float:
    return N * A + N * B * (M_D - r * (M_D - 1.0))


def tiered_storage(r: float) -> float:
    return N * A + N * B * r


def solve_tiered_interval() -> dict:
    a_traffic_const = N * A + N * B * M_D          # r=0 时 T
    k_t = N * B * (M_D - 1.0)                       # dT/dr 绝对值
    r_l = max(0.0, (a_traffic_const - T_CAP) / k_t)   # 流量下界
    r_u = min(1.0, (S_CAP - N * A) / (N * B))          # 存储上界
    r_star = 0.38                                      # 建议工作点（区间内、留余量）

    def endpoint(r: float, role: str) -> dict:
        t = tiered_traffic(r)
        s = tiered_storage(r)
        return {
            "r": round(r, 4),
            "role": role,
            "T_mb": round(t, 1),
            "S_mb": round(s, 1),
            "traffic_vs_cap": round(t / T_CAP, 4),
            "storage_vs_cap": round(s / S_CAP, 4),
            "saving_vs_baseline": round(1.0 - t / T0_BASELINE, 4),
        }

    e_lo = endpoint(r_l, "流量约束端 r_L（T=T_cap）")
    e_hi = endpoint(r_u, "存储约束端 r_U（S=S_cap）")
    e_star = endpoint(r_star, "建议工作点 r*=0.38")
    return {
        "policy": "thumb 全量缓存 + HD 按比例 r 额外缓存（分层）",
        "T0_baseline_mb": round(T0_BASELINE, 1),
        "T_cap_mb": round(T_CAP, 1),
        "thumb_layer_storage_mb": round(N * A, 1),
        "r_low_traffic": round(r_l, 4),
        "r_high_storage": round(r_u, 4),
        "interval_width": round(r_u - r_l, 4),
        "nonempty": r_l <= r_u,
        "endpoints": {"low": e_lo, "high": e_hi, "recommended": e_star},
        "endpoint_deltas": {
            "delta_r": round(r_u - r_l, 4),
            "delta_T_mb_low_minus_high": round(e_lo["T_mb"] - e_hi["T_mb"], 1),
            "delta_S_mb_high_minus_low": round(e_hi["S_mb"] - e_lo["S_mb"], 1),
            "note": "从 r_L 走到 r_U：存储增加 ΔS，流量减少 ΔT；比值 |ΔT/ΔS| = (m_D-1) = 2。",
        },
        "slopes_per_unit_r": {
            "dS_dr_mb": round(N * B, 1),
            "minus_dT_dr_mb": round(N * B * (M_D - 1.0), 1),
        },
    }


def sensitivity_grid() -> dict:
    s_caps = [64, 96, 120, 160, 200]
    etas = [0.40, 0.45, 0.50, 0.55, 0.60]
    a_const = N * A + N * B * M_D
    k_t = N * B * (M_D - 1.0)
    grid = []
    for sc in s_caps:
        row = []
        r_u = min(1.0, (sc - N * A) / (N * B))
        for eta in etas:
            t_cap = (1 - eta) * T0_BASELINE
            r_l = max(0.0, (a_const - t_cap) / k_t)
            ok = r_l <= r_u + 1e-12 and r_u >= 0
            width = max(0.0, r_u - r_l) if ok else None
            row.append(
                {
                    "S_cap_mb": sc,
                    "eta": eta,
                    "T_cap_mb": round(t_cap, 1),
                    "r_low": round(r_l, 3),
                    "r_high": round(r_u, 3),
                    "feasible": bool(ok),
                    "width": (round(width, 3) if width is not None else None),
                }
            )
        grid.append(row)
    return {"S_caps_mb": s_caps, "etas": etas, "cells": grid}


def blank_model() -> dict:
    b0 = P["blank_control"]
    size_ratio = A / B
    return {
        "control_blank_rate_measured": b0,
        "control_desc": "无本地占位 + 单档高清 + 弱网重试 5 次（题给实测锚点 31%）",
        "thumb_over_hd_bytes_ratio": round(size_ratio, 4),
        "projected_thumb_terminal_failure": {
            "linear_alpha_1": round(b0 * size_ratio, 4),
            "sqrt_alpha_0_5": round(b0 * size_ratio**0.5, 4),
        },
        "perceived_blank_with_placeholder": "≈0（占位为本地资源，渲染成功率近 100%；失败时保留骨架/缩略+重试入口，不再是白屏转圈）",
        "interpretation": "31% 为唯一实测锚点；2.9%~9.4% 为由字节比一阶外推的规划估计，须以 A/B 校准。",
    }


def network_split_policy() -> list[dict]:
    return [
        {
            "network": "WiFi / 5G 优网",
            "placeholder": "本地骨架+模糊占位",
            "list_tier": "thumb 360w/24KB",
            "detail_zoom_tier": "HD 1280w/260KB，后台预取；高价值图可选原图",
            "cache_ratio": "HD/原图预取资格最宽、优先占用 HD 配额；但全局 HD 覆盖率 r 仍受 r_U=0.485 与 120MB 上限 + LRU 收口（r 是缓存状态量，不按网络相加）",
            "retries": "3 次，指数退避",
            "blank_behavior": "缩略即时出，HD 渐进清晰，基本无空白",
        },
        {
            "network": "4G / 5G 蜂窝",
            "placeholder": "本地骨架+模糊占位",
            "list_tier": "thumb 360w/24KB",
            "detail_zoom_tier": "先 thumb 后 HD；首详情拉 HD 并缓存，高互动预取",
            "cache_ratio": "HD 首详情缓存 + 高互动预取，推动全局 r 落入 [0.296, 0.485]，名义工作点 r*=0.38",
            "retries": "2 次，指数退避 + 超时分级",
            "blank_behavior": "列表不空白；详情先见缩略再升级",
        },
        {
            "network": "弱网（2G/3G/差 4G，31% 空白所在队列）",
            "placeholder": "本地骨架 + 已缓存 thumb 必出",
            "list_tier": "仅 thumb 360w/24KB（为 HD 的 1/10.8 字节）",
            "detail_zoom_tier": "不自动拉 HD；用户点放大才按需请求 HD，失败保留 thumb+可重试",
            "cache_ratio": "不触发 HD 自动缓存（对 r 的增量为 0）；缩略图层全量仅 19.2MB，受保护不参与 HD 淘汰",
            "retries": "5 次盲目重试 → 2 次 + 熔断/退避，避免失败重试放大流量",
            "blank_behavior": "无白屏；技术失败率规划估计 2.9%~9.4%（锚点外推）",
        },
    ]


# ---------------------------------------------------------------- 计算结果
uniform_rows = solve_uniform_tiers()
hd_gap = solve_uniform_hd_gap()
tiered = solve_tiered_interval()
sens = sensitivity_grid()
blank = blank_model()
split = network_split_policy()

result = {
    "task": "弱网图片占位/降级缺失下，缓存比例 × 清晰度档位联立可行区间",
    "params": PARAMS,
    "derived": {
        "m_events_per_image": M,
        "T0_baseline_mb": round(T0_BASELINE, 1),
        "T_cap_mb": round(T_CAP, 1),
        "thumb_size_mb": A,
        "hd_size_mb": B,
    },
    "uniform_single_tier": uniform_rows,
    "uniform_hd_empty_gap_check": hd_gap,
    "tiered_split_interval": tiered,
    "sensitivity": sens,
    "blank_ab_model": blank,
    "network_split_policy": split,
    "headline": {
        "uniform_joint_interval_exists_for_clarity_pass": any(r["joint_feasible"] for r in uniform_rows),
        "tiered_interval": [tiered["r_low_traffic"], tiered["r_high_storage"]],
        "endpoint_delta_T_mb": tiered["endpoint_deltas"]["delta_T_mb_low_minus_high"],
        "endpoint_delta_S_mb": tiered["endpoint_deltas"]["delta_S_mb_high_minus_low"],
    },
}

(DATA / "cache_interval_result.json").write_text(
    json.dumps(result, ensure_ascii=False, indent=2), encoding="utf-8"
)

# CSV：统一单档分档
with (DATA / "interval_by_tier_uniform.csv").open("w", newline="", encoding="utf-8-sig") as f:
    w = csv.DictWriter(f, fieldnames=list(uniform_rows[0].keys()))
    w.writeheader()
    w.writerows(uniform_rows)

# CSV：分层区间端点
with (DATA / "tiered_endpoints.csv").open("w", newline="", encoding="utf-8-sig") as f:
    w = csv.writer(f)
    w.writerow(["endpoint", "r", "T_mb", "S_mb", "traffic_vs_cap", "storage_vs_cap", "saving_vs_baseline"])
    for key in ("low", "high", "recommended"):
        e = tiered["endpoints"][key]
        w.writerow([e["role"], e["r"], e["T_mb"], e["S_mb"], e["traffic_vs_cap"], e["storage_vs_cap"], e["saving_vs_baseline"]])
    d = tiered["endpoint_deltas"]
    w.writerow(["Δ(high-low)", d["delta_r"], f"-{d['delta_T_mb_low_minus_high']}", d["delta_S_mb_high_minus_low"], "", "", ""])

# CSV：敏感性网格
with (DATA / "sensitivity_grid.csv").open("w", newline="", encoding="utf-8-sig") as f:
    w = csv.writer(f)
    w.writerow(["S_cap_mb", "eta_target", "T_cap_mb", "r_low", "r_high", "feasible", "interval_width"])
    for row in sens["cells"]:
        for c in row:
            w.writerow([c["S_cap_mb"], c["eta"], c["T_cap_mb"], c["r_low"], c["r_high"], c["feasible"], c["width"]])


# ---------------------------------------------------------------- 图 1：区间地图
def chart_interval_map() -> None:
    fig, ax = plt.subplots(figsize=(10.8, 6.9))
    ax.set_xlim(0, 1.0)
    ax.set_ylim(-1.25, 4.35)
    ax.set_xticks([0, 0.25, 0.5, 0.75, 1.0])
    ax.set_xticklabels(["0", "0.25", "0.50", "0.75", "1.00"])
    ax.set_xlabel("缓存比例 r（该清晰度档位在图片池 N=800 中的覆盖比例）", fontsize=12)
    ax.set_yticks([3, 1.6, 0])
    ax.set_yticklabels(
        [
            "统一单档 · 高清 HD 1280w（过放大清晰度线）",
            "统一单档 · 缩略/标清 ≤720w（数值可行，放大糊）",
            "分层+按网络分流 · HD 推广比例 r（推荐策略）",
        ],
        fontsize=11.5,
    )
    ax.grid(axis="x", linestyle="-", linewidth=0.8)
    ax.set_axisbelow(True)
    for spine in ("top", "right", "left"):
        ax.spines[spine].set_visible(False)
    ax.tick_params(length=0)

    r_t, r_s = hd_gap["r_traffic_bound"], hd_gap["r_storage_bound"]
    r_l, r_u = tiered["r_low_traffic"], tiered["r_high_storage"]

    # 行 y=3：统一高清——互斥缺口（数值核对见图 2 与报告表）
    y = 3
    ax.plot([0, 1], [y, y], color=C_GRID, lw=6, solid_capstyle="butt", zorder=1)
    ax.add_patch(
        plt.Rectangle((r_s, y - 0.17), r_t - r_s, 0.34, facecolor=C_RED,
                      alpha=0.22, edgecolor=C_RED, hatch="////", lw=1.3, zorder=3)
    )
    ax.scatter([r_t], [y], marker="o", s=95, color=C_BLUE, zorder=5, edgecolor="white", linewidth=1.4)
    ax.scatter([r_s], [y], marker="o", s=95, color=C_ORANGE, zorder=5, edgecolor="white", linewidth=1.4)
    ax.text((r_s + r_t) / 2, 4.18,
            f"空区间 [{r_s:.3f}, {r_t:.3f}]，宽 Δr={r_t-r_s:.3f}：流量/存储两约束互斥",
            ha="center", va="top", fontsize=10.5, color=C_RED, fontweight="bold")
    ax.text(0.601, 3.86,
            "存储端 r_S=0.577：S=120MB 封顶，但 T=560MB（超预算 40MB）\n"
            "流量端 r_T=0.625：T=520MB 达标，但 S=130MB（超上限 10MB）",
            ha="center", va="top", fontsize=9.3, color=C_SUB, linespacing=1.6)
    ax.text(0.985, y, "√ 清晰度达标", ha="right", va="center", fontsize=10,
            color=C_GREEN, fontweight="bold")

    # 行 y=1.6：低清档数值区间但清晰度失败
    y = 1.6
    ax.plot([0, 1], [y, y], color=C_AMBER, lw=12, alpha=0.62, solid_capstyle="round", zorder=2)
    ax.scatter([0.015], [y], marker="o", s=54, color=C_AMBER, zorder=4,
               edgecolor="white", linewidth=1.1)
    ax.text(0.99, y, "× 放大模糊", ha="right", va="center", fontsize=10.5,
            color=C_RED, fontweight="bold")

    # 行 y=0：推荐分层区间
    y = 0
    ax.plot([r_l, r_u], [y, y], color=C_GREEN, lw=13, solid_capstyle="round", zorder=3)
    ax.scatter([r_l], [y], marker="o", s=110, color=C_BLUE, zorder=5, edgecolor="white", linewidth=1.5)
    ax.scatter([r_u], [y], marker="o", s=110, color=C_ORANGE, zorder=5, edgecolor="white", linewidth=1.5)
    ax.scatter([tiered["endpoints"]["recommended"]["r"]], [y], marker="*", s=260,
               color=C_INK, zorder=6, edgecolor="white", linewidth=0.9)
    ax.text((r_l + r_u) / 2, 0.36,
            f"联立可行区间 [{r_l:.3f}, {r_u:.3f}]，宽 {r_u-r_l:.3f}　★ 建议工作点 r*=0.38",
            ha="center", va="bottom", fontsize=11.5, color=C_GREEN, fontweight="bold")
    ax.text(r_l, -0.30, f"r_L={r_l:.3f}\n流量约束端", ha="center", va="top",
            fontsize=9.5, color=C_INK, linespacing=1.35)
    ax.text(r_u, -0.30, f"r_U={r_u:.3f}\n存储约束端", ha="center", va="top",
            fontsize=9.5, color=C_INK, linespacing=1.35)

    legend_handles = [
        Line2D([0], [0], marker="o", color="none", markerfacecolor=C_BLUE, markeredgecolor="white",
               markersize=11, label="流量约束下界 r_T（T≤T_cap）"),
        Line2D([0], [0], marker="o", color="none", markerfacecolor=C_ORANGE, markeredgecolor="white",
               markersize=11, label="存储约束上界 r_S（S≤S_cap）"),
        Patch(facecolor=C_GREEN, alpha=0.4, edgecolor=C_GREEN, label="三约束同时满足的可行区间"),
        Patch(facecolor=C_RED, alpha=0.25, hatch="////", edgecolor=C_RED, label="约束互斥的空区间"),
        Line2D([0], [0], marker="*", color="none", markerfacecolor=C_INK, markeredgecolor="white",
               markersize=15, label="建议工作点 r*=0.38"),
    ]
    ax.legend(handles=legend_handles, loc="upper center", bbox_to_anchor=(0.5, -0.15),
              ncol=3, frameon=False, fontsize=9.8, handlelength=1.8, columnspacing=1.6)
    fig.suptitle("缓存比例 × 清晰度档位：联立区间（基线 N=800，m_L=2 / m_D=3，S_cap=120MB，流量目标 −50%）",
                 fontsize=13.5, fontweight="bold", y=0.975)
    fig.tight_layout(rect=(0, 0.07, 1, 0.94))
    fig.savefig(CHART / "interval_map.png", dpi=180)
    plt.close(fig)


# ---------------------------------------------------------------- 图 2：端点权衡（双面板，不同量纲不共轴）
def chart_endpoint_tradeoff() -> None:
    r = np.linspace(0, 0.6, 300)
    t_curve = np.array([tiered_traffic(x) for x in r])
    s_curve = np.array([tiered_storage(x) for x in r])
    r_l, r_u = tiered["r_low_traffic"], tiered["r_high_storage"]
    e_l, e_u = tiered["endpoints"]["low"], tiered["endpoints"]["high"]
    dT = tiered["endpoint_deltas"]["delta_T_mb_low_minus_high"]
    dS = tiered["endpoint_deltas"]["delta_S_mb_high_minus_low"]

    fig, (axT, axS) = plt.subplots(2, 1, figsize=(10.0, 7.8), sharex=True)
    for ax in (axT, axS):
        ax.axvspan(r_l, r_u, color=C_GREEN, alpha=0.10, zorder=0)
        ax.grid(True, linestyle="-", linewidth=0.8)
        ax.set_axisbelow(True)
        for spine in ("top", "right"):
            ax.spines[spine].set_visible(False)

    # 上：流量
    axT.plot(r, t_curve, color=C_BLUE, lw=2.8, label="周期流量 T(r)=643.2−416r MB")
    axT.axhline(T_CAP, color=C_SUB, ls="--", lw=1.7)
    axT.text(0.012, T_CAP + 10, "流量预算 T_cap=520 MB（现状 1040MB，目标降 50%）",
             ha="left", va="bottom", fontsize=9.8, color=C_SUB)
    axT.scatter([r_l, r_u], [e_l["T_mb"], e_u["T_mb"]], s=95, color=C_BLUE, zorder=5,
                edgecolor="white", linewidth=1.5)
    axT.annotate("r_L 流量端：T=520 MB（=预算）", xy=(r_l, e_l["T_mb"]),
                 xytext=(r_l - 0.022, 468), fontsize=9.8, color=C_INK, ha="right",
                 arrowprops=dict(arrowstyle="-", color=C_GRAY, lw=0.9))
    axT.annotate("r_U 存储端：T=441.6 MB", xy=(r_u, e_u["T_mb"]),
                 xytext=(r_u + 0.022, 478), fontsize=9.8, color=C_INK, ha="left",
                 arrowprops=dict(arrowstyle="-", color=C_GRAY, lw=0.9))
    axT.text(0.39, 612, f"端点流量差 ΔT = {dT:.1f} MB（r_L 端 520 → r_U 端 441.6）",
             ha="center", fontsize=11, color=C_RED, fontweight="bold")
    axT.set_ylabel("周期图片流量 T (MB)", fontsize=12)
    axT.set_ylim(260, 690)
    axT.legend(loc="upper right", frameon=False, fontsize=10)
    axT.set_title("区间两端的流量与存储占用核对（分层策略：缩略图全量 + HD 按 r 缓存）",
                  fontsize=13, fontweight="bold", pad=12)

    # 下：存储
    axS.plot(r, s_curve, color=C_ORANGE, lw=2.8, label="缓存存储 S(r)=19.2+208r MB")
    axS.axhline(S_CAP, color=C_SUB, ls="--", lw=1.7)
    axS.text(0.012, 116, "存储上限 S_cap=120 MB",
             ha="left", va="top", fontsize=9.8, color=C_SUB)
    axS.scatter([r_l, r_u], [e_l["S_mb"], e_u["S_mb"]], s=95, color=C_ORANGE, zorder=5,
                edgecolor="white", linewidth=1.5)
    axS.annotate("r_U 存储端：S=120 MB（=上限）", xy=(r_u, e_u["S_mb"]),
                 xytext=(r_u - 0.022, 133), fontsize=9.8, color=C_INK, ha="right",
                 arrowprops=dict(arrowstyle="-", color=C_GRAY, lw=0.9))
    axS.annotate("r_L 流量端：S=80.8 MB（占上限 67%）", xy=(r_l, e_l["S_mb"]),
                 xytext=(r_l + 0.022, 64), fontsize=9.8, color=C_INK, ha="left",
                 arrowprops=dict(arrowstyle="-", color=C_GRAY, lw=0.9))
    axS.text(0.40, 22, f"端点存储差 ΔS = {dS:.1f} MB（r_U 比 r_L 多占）",
             ha="center", fontsize=11, color=C_GREEN, fontweight="bold")
    axS.set_ylabel("缓存存储占用 S (MB)", fontsize=12)
    axS.set_xlabel("HD 档缓存覆盖比例 r", fontsize=12)
    axS.set_xlim(0, 0.6)
    axS.set_ylim(0, 145)
    axS.set_xticks([0, 0.1, 0.2, 0.3, 0.4, 0.5, 0.6])
    axS.legend(loc="upper left", frameon=False, fontsize=10)

    fig.tight_layout()
    fig.savefig(CHART / "endpoints_tradeoff.png", dpi=180)
    plt.close(fig)


# ---------------------------------------------------------------- 图 3：敏感性热力图
def chart_sensitivity() -> None:
    cells = sens["cells"]
    scaps = sens["S_caps_mb"][::-1]          # 纵轴从上到下 200→64
    etas = sens["etas"]
    width_mat = np.full((len(scaps), len(etas)), np.nan)
    feas_mat = np.zeros((len(scaps), len(etas)), dtype=bool)
    for i, sc in enumerate(scaps):
        row = next(rr for rr in cells if rr[0]["S_cap_mb"] == sc)
        for j, c in enumerate(row):
            if c["width"] is not None:
                width_mat[i, j] = c["width"]
            feas_mat[i, j] = c["feasible"]

    fig, ax = plt.subplots(figsize=(9.6, 5.6))
    cmap = plt.cm.Blues.copy()
    cmap.set_bad(color="#f3d9d7")
    vmax = 0.85
    im = ax.imshow(np.ma.masked_invalid(width_mat), cmap=cmap, vmin=0, vmax=vmax, aspect="auto")

    ax.set_xticks(range(len(etas)))
    ax.set_xticklabels([f"{int(e*100)}%" for e in etas], fontsize=12)
    ax.set_yticks(range(len(scaps)))
    ax.set_yticklabels([f"{sc} MB" for sc in scaps], fontsize=12)
    ax.set_xlabel("流量下降目标 η（相对现状 1040MB）", fontsize=12)
    ax.set_ylabel("存储上限 S_cap", fontsize=12)
    ax.set_title("可行区间宽度 r_U−r_L 对参数的敏感性（红格=区间为空，需改策略）",
                 fontsize=13, fontweight="bold", pad=12)

    for i in range(len(scaps)):
        for j in range(len(etas)):
            if feas_mat[i, j]:
                w = width_mat[i, j]
                color = "white" if w > 0.45 else C_INK
                ax.text(j, i, f"{w:.2f}", ha="center", va="center", fontsize=11, color=color)
            else:
                ax.text(j, i, "空", ha="center", va="center", fontsize=12, color=C_RED, fontweight="bold")
            ax.add_patch(plt.Rectangle((j - 0.5, i - 0.5), 1, 1, fill=False, edgecolor=C_SURF, lw=2))

    bi = scaps.index(120)
    bj = etas.index(0.50)
    ax.add_patch(plt.Rectangle((bj - 0.5, bi - 0.5), 1, 1, fill=False, edgecolor=C_INK, lw=2.6))
    ax.text(bj + 0.44, bi - 0.42, "基线", ha="right", va="top", fontsize=9,
            color=C_INK, fontweight="bold")

    cb = fig.colorbar(im, ax=ax, fraction=0.035, pad=0.02)
    cb.set_label("区间宽度（r 单位）", fontsize=11)
    cb.outline.set_edgecolor(C_AXIS)
    ax.tick_params(length=0)
    fig.tight_layout()
    fig.savefig(CHART / "feasibility_grid.png", dpi=180)
    plt.close(fig)


# ---------------------------------------------------------------- 图 4：占位 A/B 空白率
def chart_blank_ab() -> None:
    fig, ax = plt.subplots(figsize=(9.0, 5.6))
    labels = ["A 版：无本地占位\n单档高清 + 重试 5 次（现状）",
              "B 版：本地占位 + 缩略优先\n+ 按网络分流（方案，规划估算）"]
    v_central = blank["projected_thumb_terminal_failure"]["linear_alpha_1"] * 100
    v_high = blank["projected_thumb_terminal_failure"]["sqrt_alpha_0_5"] * 100
    vals = [blank["control_blank_rate_measured"] * 100, v_central]
    colors = [C_RED, C_GREEN]
    bars = ax.bar([0, 1], vals, width=0.52, color=colors, edgecolor="white", linewidth=1.5, zorder=3)
    bars[1].set_hatch("///")
    bars[1].set_alpha(0.88)
    ax.errorbar([1], [v_central], yerr=[[0], [v_high - v_central]], fmt="none",
                ecolor=C_GREEN, elinewidth=2.2, capsize=8, capthick=2.2, zorder=4)

    ax.text(0, vals[0] + 0.9, "实测锚点 31.0%", ha="center", fontsize=12, fontweight="bold", color=C_INK)
    ax.text(1, v_central + 2.6, "中央估计 ≈2.9%", ha="center", fontsize=11.5,
            fontweight="bold", color=C_INK, zorder=6,
            bbox=dict(facecolor=C_SURF, edgecolor=C_GREEN, boxstyle="round,pad=0.28", linewidth=1.2))
    ax.text(1, v_high + 1.0, f"保守上界 {v_high:.1f}%", ha="center", fontsize=10, color=C_SUB)
    ax.text(1, 16.5, "本地占位随包内置：加载失败也不出现白屏，感知空白 ≈ 0",
            ha="center", fontsize=10, color=C_SUB)

    ax.set_xticks([0, 1])
    ax.set_xticklabels(labels, fontsize=11)
    ax.set_ylabel("弱网队列空白页占比 (%)", fontsize=12)
    ax.set_ylim(0, 38)
    ax.set_yticks([0, 10, 20, 30])
    ax.grid(axis="y", linestyle="-", linewidth=0.8)
    ax.set_axisbelow(True)
    for spine in ("top", "right"):
        ax.spines[spine].set_visible(False)
    ax.set_title("占位 / 不占位两版摊开：空白页占比（31% 为题给实测，B 版为模型估算，待 A/B 验证）",
                 fontsize=12.5, fontweight="bold", pad=12)
    fig.tight_layout()
    fig.savefig(CHART / "blank_ab.png", dpi=180)
    plt.close(fig)


def main() -> None:
    chart_interval_map()
    chart_endpoint_tradeoff()
    chart_sensitivity()
    chart_blank_ab()

    print("=" * 72)
    print(f"基线派生：T0={T0_BASELINE:.1f} MB  T_cap={T_CAP:.1f} MB  (N={N}, m={M})")
    print("-" * 72)
    print("统一单档策略分档结果：")
    for r in uniform_rows:
        print(
            f"  {r['tier_name']:<14} w={r['width_px']:>4} s={r['size_mb']:.3f}MB "
            f"rT={r['r_traffic_lower_raw']:>7} rS={r['r_storage_upper']:>6} "
            f"区间[{r['interval_low']},{r['interval_high']}] "
            f"清晰度过={r['clarity_pass_zoom']} 联立可行={r['joint_feasible']}"
        )
    print("-" * 72)
    g = hd_gap
    print(f"统一高清缺口：r_T={g['r_traffic_bound']} r_S={g['r_storage_bound']} "
          f"gap={g['gap_width']}")
    print(f"  流量端: T={g['traffic_endpoint']['T_mb']} S={g['traffic_endpoint']['S_mb']}")
    print(f"  存储端: T={g['storage_endpoint']['T_mb']} S={g['storage_endpoint']['S_mb']}")
    print(f"  两端差值: ΔT={g['delta_T_mb_between_ends']} MB, ΔS={g['delta_S_mb_between_ends']} MB")
    print("-" * 72)
    t = tiered
    print(f"分层+分流区间: [{t['r_low_traffic']}, {t['r_high_storage']}] 宽={t['interval_width']}")
    for k in ("low", "high", "recommended"):
        e = t["endpoints"][k]
        print(f"  {e['role']:<28} r={e['r']:<7} T={e['T_mb']:>6} MB S={e['S_mb']:>6} MB "
              f"流量利用率={e['traffic_vs_cap']:.3f} 存储利用率={e['storage_vs_cap']:.3f} "
              f"降幅={e['saving_vs_baseline']:.3f}")
    d = t["endpoint_deltas"]
    print(f"  端点差值: Δr={d['delta_r']}  ΔT={d['delta_T_mb_low_minus_high']} MB  "
          f"ΔS={d['delta_S_mb_high_minus_low']} MB")
    print("-" * 72)
    print("敏感性网格（宽度 / 空）：")
    for row in sens["cells"]:
        print("  S_cap=%3dMB | " % row[0]["S_cap_mb"] +
              "  ".join(f"η={c['eta']:.2f}:{('空' if not c['feasible'] else c['width'])}" for c in row))
    print("-" * 72)
    print(f"空白模型：控制组 {blank['control_blank_rate_measured']:.2%}；"
          f"thumb 外推 {blank['projected_thumb_terminal_failure']['linear_alpha_1']:.2%}"
          f"（保守 {blank['projected_thumb_terminal_failure']['sqrt_alpha_0_5']:.2%}）")
    print("=" * 72)
    print("输出：", DATA / "cache_interval_result.json")
    for p in sorted(CHART.glob("*.png")):
        print("chart:", p)


if __name__ == "__main__":
    main()
