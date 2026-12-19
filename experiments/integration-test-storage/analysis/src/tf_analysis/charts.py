"""Reproducible SVG/PNG chart generation pipeline."""

from __future__ import annotations

from pathlib import Path
from typing import Iterable

import matplotlib

matplotlib.use("Agg")
import matplotlib.pyplot as plt
import numpy as np
import pandas as pd
from matplotlib.lines import Line2D

from tf_analysis.loader import ExperimentData
from tf_analysis.stats import AnalysisResults

# Colorblind-safe palette (Okabe-Ito inspired)
CONFIG_PALETTE = [
    "#D55E00",  # vermilion
    "#CC79A7",  # reddish purple
    "#0072B2",  # blue
    "#009E73",  # bluish green
    "#E69F00",  # orange
    "#56B4E9",  # sky blue
    "#F0E442",  # yellow
    "#333333",  # dark grey
]

STORAGE_COLORS = {
    "storage": "#D55E00",
    "tmpfs": "#0072B2",
}

PKG_COLORS = ["#0072B2", "#009E73", "#E69F00", "#D55E00", "#CC79A7", "#333333"]
PAR_LINESTYLES = ["-", "--", "-.", ":"]


def _configure_style() -> None:
    plt.rcParams.update(
        {
            "font.family": "DejaVu Sans",
            "font.size": 9.5,
            "axes.titlesize": 11.0,
            "axes.titleweight": "bold",
            "axes.labelsize": 10,
            "xtick.labelsize": 8.5,
            "ytick.labelsize": 8.5,
            "legend.fontsize": 8.5,
            "figure.titlesize": 12.5,
            "axes.spines.top": False,
            "axes.spines.right": False,
            "axes.grid": True,
            "grid.alpha": 0.25,
            "grid.linestyle": "--",
            "svg.fonttype": "none",
        }
    )


def _controlled_summary(exp_manifest: dict) -> str:
    ctrl = exp_manifest.get("controlled") or {}
    return (
        f"Config: {ctrl.get('postgres_image', 'postgres:18')}, "
        f"max_conns={ctrl.get('max_connections', '?')}, "
        f"pool_max={ctrl.get('pool_max_conns', '?')}, "
        f"timeouts(setup={ctrl.get('setup_timeout_s', '?')}s, "
        f"ping={ctrl.get('ping_timeout_s', '?')}s, "
        f"teardown={ctrl.get('teardown_timeout_s', '?')}s)"
    )


def _finalize_chart(
    fig: plt.Figure,
    out_dir: Path,
    stem: str,
    formats: Iterable[str],
    title: str,
    subtitle: str,
    caveat: str,
    top_rect: float = 0.90,
    bottom_rect: float = 0.05,
) -> list[Path]:
    fig.suptitle(title, x=0.02, y=0.985, ha="left", fontsize=12, fontweight="bold")
    fig.text(0.02, 0.945, subtitle, ha="left", va="top", fontsize=8.5, color="#333333")
    fig.text(0.02, 0.01, f"Caveat: {caveat}", ha="left", va="bottom", fontsize=7.5, color="#555555")
    fig.tight_layout(rect=(0.0, bottom_rect, 1.0, top_rect))

    saved: list[Path] = []
    for fmt in formats:
        p = out_dir / f"{stem}.{fmt}"
        kwargs = {"dpi": 300} if fmt.lower() == "png" else {}
        fig.savefig(p, format=fmt, **kwargs)
        saved.append(p)
    plt.close(fig)
    return saved


def _config_order(df: pd.DataFrame) -> list[str]:
    if df.empty:
        return []
    ordered = (
        df[["storage_mode", "package_parallel", "test_parallel", "config_label"]]
        .drop_duplicates()
        .sort_values(["storage_mode", "package_parallel", "test_parallel"])
    )
    return ordered["config_label"].tolist()


def _pp_pairs(df: pd.DataFrame) -> list[tuple[int, int]]:
    if df.empty:
        return []
    pairs = (
        df[["package_parallel", "test_parallel"]]
        .drop_duplicates()
        .sort_values(["package_parallel", "test_parallel"])
    )
    return [(int(r.package_parallel), int(r.test_parallel)) for r in pairs.itertuples(index=False)]


def _color_map(configs: list[str]) -> dict[str, str]:
    return {cfg: CONFIG_PALETTE[i % len(CONFIG_PALETTE)] for i, cfg in enumerate(configs)}


def _is_dense(configs: list[str]) -> bool:
    return len(configs) > 8


def _has_aliased_concurrency(df: pd.DataFrame) -> bool:
    if df.empty:
        return False
    pairs_per_conc = (
        df[["package_parallel", "test_parallel", "concurrency"]]
        .drop_duplicates()
        .groupby("concurrency")
        .size()
    )
    return bool((pairs_per_conc > 1).any())


def _draw_heatmap(
    ax: plt.Axes,
    grid: pd.DataFrame,
    title: str,
    cbar_label: str,
    cmap: str = "YlOrRd",
    fmt: str = ".0f",
    vmin: float | None = None,
    vmax: float | None = None,
) -> None:
    arr = grid.to_numpy(dtype=float)
    im = ax.imshow(arr, aspect="auto", cmap=cmap, vmin=vmin, vmax=vmax)
    ax.set_xticks(np.arange(len(grid.columns)))
    ax.set_xticklabels([str(c) for c in grid.columns])
    ax.set_yticks(np.arange(len(grid.index)))
    ax.set_yticklabels([str(r) for r in grid.index])
    ax.set_xlabel("test_parallel (-parallel)")
    ax.set_ylabel("package_parallel (-p)")
    ax.set_title(title, fontsize=10)
    ax.grid(False)

    finite = arr[np.isfinite(arr)]
    mid = (float(np.min(finite)) + float(np.max(finite))) / 2.0 if len(finite) else 0.0
    if vmin is not None and vmax is not None:
        mid = (vmin + vmax) / 2.0
    for i in range(arr.shape[0]):
        for j in range(arr.shape[1]):
            val = arr[i, j]
            txt = "—" if np.isnan(val) else format(val, fmt)
            txt_color = "white" if (np.isfinite(val) and val > mid) else "#111111"
            ax.text(j, i, txt, ha="center", va="center", color=txt_color, fontsize=8.5, fontweight="bold")

    cbar = ax.figure.colorbar(im, ax=ax, fraction=0.046, pad=0.04)
    cbar.set_label(cbar_label, fontsize=8.5)


def chart_01_ecdf_provisioning(
    data: ExperimentData, results: AnalysisResults, out_dir: Path, formats: Iterable[str]
) -> list[Path]:
    prov = data.provisioning_df
    m_prov = prov[(~prov["is_warmup"]) & (prov["event_type"] == "provision")].dropna(
        subset=["total_provision_ms"]
    )
    configs = _config_order(results.measured_runs)
    n_runs = len(results.measured_runs)
    n_obs = len(m_prov)
    ctrl = data.experiment_manifest.get("controlled") or {}
    ping_ms = float(ctrl.get("ping_timeout_s", 5)) * 1000.0
    setup_ms = float(ctrl.get("setup_timeout_s", 15)) * 1000.0

    if not _is_dense(configs):
        cmap = _color_map(configs)
        fig, ax = plt.subplots(figsize=(9.5, 5.5))
        for cfg in configs:
            vals = np.sort(m_prov[m_prov["config_label"] == cfg]["total_provision_ms"].to_numpy())
            if len(vals) == 0:
                continue
            y = np.arange(1, len(vals) + 1) / len(vals)
            ax.step(vals, y, where="post", label=f"{cfg} (N={len(vals)})", color=cmap[cfg], linewidth=1.8)
        ax.axvline(ping_ms, color="#B22222", linestyle=":", linewidth=1.2, label=f"Ping timeout ({ping_ms:.0f} ms)")
        ax.axvline(setup_ms, color="#8B0000", linestyle="--", linewidth=1.2, label=f"Setup timeout ({setup_ms:.0f} ms)")
        ax.set_xscale("log")
        ax.set_xlabel("Provisioning Latency (ms, log scale)")
        ax.set_ylabel("Empirical CDF (proportion <= x)")
        ax.set_ylim(0, 1.02)
        ax.legend(loc="lower right", frameon=True)
        return _finalize_chart(
            fig,
            out_dir,
            "01_ecdf_provisioning_latency",
            formats,
            title="ECDF of Per-Test Provisioning Latency",
            subtitle=f"{_controlled_summary(data.experiment_manifest)} | n={n_runs} measured runs, N={n_obs} observations",
            caveat="Warmups excluded; failed/timeout observations retained (right-censored at ping/setup timeout). Observations within a run are clustered.",
        )

    modes = sorted(m_prov["storage_mode"].unique())
    pkgs = sorted(m_prov["package_parallel"].unique())
    pars = sorted(m_prov["test_parallel"].unique())
    pkg_cmap = {p: PKG_COLORS[i % len(PKG_COLORS)] for i, p in enumerate(pkgs)}
    par_lmap = {par: PAR_LINESTYLES[i % len(PAR_LINESTYLES)] for i, par in enumerate(pars)}

    fig, axes = plt.subplots(1, len(modes), figsize=(13.5, 6.2), sharex=True, sharey=True)
    if len(modes) == 1:
        axes = [axes]

    for ax, mode in zip(axes, modes):
        sub_m = m_prov[m_prov["storage_mode"] == mode]
        for p in pkgs:
            for par in pars:
                vals = np.sort(
                    sub_m[(sub_m["package_parallel"] == p) & (sub_m["test_parallel"] == par)][
                        "total_provision_ms"
                    ].to_numpy()
                )
                if len(vals) == 0:
                    continue
                y = np.arange(1, len(vals) + 1) / len(vals)
                ax.step(vals, y, where="post", color=pkg_cmap[p], linestyle=par_lmap[par], linewidth=1.6)
        ax.axvline(ping_ms, color="#B22222", linestyle=":", linewidth=1.1)
        ax.axvline(setup_ms, color="#8B0000", linestyle="--", linewidth=1.1)
        ax.set_xscale("log")
        ax.set_ylim(0, 1.02)
        ax.set_title(f"storage_mode = {mode} (N={len(sub_m)})", fontsize=10.5)
        ax.set_xlabel("Provisioning Latency (ms, log scale)")
    axes[0].set_ylabel("Empirical CDF (proportion <= x)")

    handles = (
        [Line2D([0], [0], color=pkg_cmap[p], lw=2, label=f"p={p}") for p in pkgs]
        + [Line2D([0], [0], color="#222222", lw=1.8, linestyle=par_lmap[par], label=f"par={par}") for par in pars]
        + [
            Line2D([0], [0], color="#B22222", lw=1.2, linestyle=":", label=f"Ping ({ping_ms:.0f} ms)"),
            Line2D([0], [0], color="#8B0000", lw=1.2, linestyle="--", label=f"Setup ({setup_ms:.0f} ms)"),
        ]
    )
    fig.legend(handles=handles, loc="lower center", bbox_to_anchor=(0.5, 0.04), ncol=min(len(handles), 5), frameon=True)

    return _finalize_chart(
        fig,
        out_dir,
        "01_ecdf_provisioning_latency",
        formats,
        title="ECDF of Per-Test Provisioning Latency (Faceted by Storage Mode)",
        subtitle=f"{_controlled_summary(data.experiment_manifest)} | n={n_runs} measured runs, N={n_obs} observations",
        caveat="Warmups excluded; failed/timeout observations retained (right-censored at ping/setup timeout). Observations within a run are clustered.",
        top_rect=0.89,
        bottom_rect=0.14,
    )


def chart_02_run_wall_clock(
    data: ExperimentData, results: AnalysisResults, out_dir: Path, formats: Iterable[str]
) -> list[Path]:
    df = results.measured_runs.copy()
    configs = _config_order(df)
    n_runs = len(df)
    rng = np.random.default_rng(42)

    if not _is_dense(configs):
        fig, ax = plt.subplots(figsize=(9.5, 5.5))
        positions = np.arange(len(configs))
        data_by_cfg = [df[df["config_label"] == cfg]["wall_clock_ms"].to_numpy() / 1000.0 for cfg in configs]
        bp = ax.boxplot(
            data_by_cfg, positions=positions, widths=0.45, patch_artist=True, showfliers=False,
            medianprops={"color": "#111111", "linewidth": 2},
        )
        cmap = _color_map(configs)
        for patch, cfg in zip(bp["boxes"], configs):
            patch.set_facecolor(cmap[cfg])
            patch.set_alpha(0.35)
        ok_plotted = fail_plotted = False
        for pos, cfg in zip(positions, configs):
            sub = df[df["config_label"] == cfg]
            jitter = rng.uniform(-0.12, 0.12, size=len(sub))
            ok_mask = sub["exit_code"] == 0
            if ok_mask.any():
                ax.scatter(
                    pos + jitter[ok_mask], sub.loc[ok_mask, "wall_clock_ms"] / 1000.0,
                    color=cmap[cfg], edgecolors="#111111", s=45, zorder=3,
                    label="Run passed (exit=0)" if not ok_plotted else None,
                )
                ok_plotted = True
            if (~ok_mask).any():
                ax.scatter(
                    pos + jitter[~ok_mask], sub.loc[~ok_mask, "wall_clock_ms"] / 1000.0,
                    color="#D62728", marker="X", s=75, zorder=4,
                    label="Run failed (exit!=0)" if not fail_plotted else None,
                )
                fail_plotted = True
        ax.set_xticks(positions)
        ax.set_xticklabels(configs)
        ax.set_ylabel("Wall-Clock Run Duration (seconds)")
        ax.set_xlabel("Experiment Configuration")
        ax.legend(loc="upper left", frameon=True)
        return _finalize_chart(
            fig, out_dir, "02_run_wall_clock_repetitions", formats,
            title="Run-Level Wall-Clock Duration Across Repetitions",
            subtitle=f"{_controlled_summary(data.experiment_manifest)} | n={n_runs} measured runs",
            caveat="Every individual measured run is plotted (warmups excluded); failed runs are retained and marked with X.",
        )

    modes = sorted(df["storage_mode"].unique())
    pairs = _pp_pairs(df)
    positions = np.arange(len(pairs))
    tick_labels = [f"p{p}×{par}" for p, par in pairs]
    fig, axes = plt.subplots(len(modes), 1, figsize=(12.5, 4.0 * len(modes)), sharex=True, sharey=True)
    if len(modes) == 1:
        axes = [axes]

    ok_plotted = fail_plotted = False
    for ax, mode in zip(axes, modes):
        color = STORAGE_COLORS.get(mode, "#0072B2")
        sub_m = df[df["storage_mode"] == mode]
        vals = [
            sub_m[(sub_m["package_parallel"] == p) & (sub_m["test_parallel"] == par)]["wall_clock_ms"].to_numpy() / 1000.0
            for p, par in pairs
        ]
        bp = ax.boxplot(vals, positions=positions, widths=0.5, patch_artist=True, showfliers=False,
                        medianprops={"color": "#111111", "linewidth": 2})
        for patch in bp["boxes"]:
            patch.set_facecolor(color)
            patch.set_alpha(0.32)
        for pos, (p, par) in zip(positions, pairs):
            sub = sub_m[(sub_m["package_parallel"] == p) & (sub_m["test_parallel"] == par)]
            jitter = rng.uniform(-0.14, 0.14, size=len(sub))
            ok_mask = sub["exit_code"] == 0
            if ok_mask.any():
                ax.scatter(
                    pos + jitter[ok_mask], sub.loc[ok_mask, "wall_clock_ms"] / 1000.0,
                    color=color, edgecolors="#111111", s=38, zorder=3,
                    label="Run passed (exit=0)" if not ok_plotted else None,
                )
                ok_plotted = True
            if (~ok_mask).any():
                ax.scatter(
                    pos + jitter[~ok_mask], sub.loc[~ok_mask, "wall_clock_ms"] / 1000.0,
                    color="#D62728", marker="X", s=65, zorder=4,
                    label="Run failed (exit!=0)" if not fail_plotted else None,
                )
                fail_plotted = True
        ax.set_ylabel("Wall-Clock (s)")
        ax.set_title(f"storage_mode = {mode} (n={len(sub_m)} runs)", fontsize=10.5)

    axes[0].legend(loc="upper right", frameon=True)
    axes[-1].set_xticks(positions)
    axes[-1].set_xticklabels(tick_labels)
    axes[-1].set_xlabel("Concurrency Configuration (p<package_parallel>×<test_parallel>)")

    return _finalize_chart(
        fig, out_dir, "02_run_wall_clock_repetitions", formats,
        title="Run-Level Wall-Clock Duration Across Repetitions",
        subtitle=f"{_controlled_summary(data.experiment_manifest)} | n={n_runs} measured runs",
        caveat="Every individual measured run is plotted (warmups excluded); failed runs are retained and marked with X.",
    )


def chart_03_run_pass_fail(
    data: ExperimentData, results: AnalysisResults, out_dir: Path, formats: Iterable[str]
) -> list[Path]:
    df = results.measured_runs.copy()
    configs = _config_order(df)
    n_runs = len(df)

    def _counts_for_subset(sub: pd.DataFrame) -> tuple[int, int, int]:
        f_cnt = int((sub["exit_code"] != 0).sum())
        w_cnt = int(((sub["exit_code"] == 0) & ((sub["teardown_fail"] > 0) | (sub["provisioning_fail"] > 0))).sum())
        c_cnt = int(len(sub) - f_cnt - w_cnt)
        return c_cnt, w_cnt, f_cnt

    if not _is_dense(configs):
        clean_pass, warn_pass, failed = [], [], []
        for cfg in configs:
            c, w, f = _counts_for_subset(df[df["config_label"] == cfg])
            clean_pass.append(c)
            warn_pass.append(w)
            failed.append(f)
        x = np.arange(len(configs))
        fig, ax = plt.subplots(figsize=(9.5, 5.2))
        ax.bar(x, clean_pass, label="Pass (0 prov/teardown errors)", color="#009E73", width=0.55)
        ax.bar(x, warn_pass, bottom=clean_pass, label="Pass with teardown/prov warnings", color="#E69F00", width=0.55)
        bottom2 = np.array(clean_pass) + np.array(warn_pass)
        ax.bar(x, failed, bottom=bottom2, label="Suite Failed (exit_code != 0)", color="#D55E00", width=0.55)
        for i in range(len(configs)):
            tot = clean_pass[i] + warn_pass[i] + failed[i]
            ax.text(i, tot + 0.25, f"n={tot}\nfail={failed[i]}", ha="center", va="bottom", fontsize=8.5)
        ax.set_xticks(x)
        ax.set_xticklabels(configs)
        ax.set_ylabel("Number of Runs (count)")
        ax.set_xlabel("Experiment Configuration")
        ax.set_ylim(0, max([c + w + f for c, w, f in zip(clean_pass, warn_pass, failed)], default=1) + 2)
        ax.legend(loc="upper right", frameon=True)
        return _finalize_chart(
            fig, out_dir, "03_run_pass_fail_results", formats,
            title="Run-Level Pass / Warning / Fail Outcomes by Configuration",
            subtitle=f"{_controlled_summary(data.experiment_manifest)} | n={n_runs} measured runs",
            caveat="Warmups excluded. 'Pass with warnings' indicates exit_code=0 despite >=1 non-fatal teardown or provisioning timeout.",
        )

    modes = sorted(df["storage_mode"].unique())
    pairs = _pp_pairs(df)
    x = np.arange(len(pairs))
    tick_labels = [f"p{p}×{par}" for p, par in pairs]
    fig, axes = plt.subplots(len(modes), 1, figsize=(12.5, 3.8 * len(modes)), sharex=True, sharey=True)
    if len(modes) == 1:
        axes = [axes]

    max_tot = 1
    for ax, mode in zip(axes, modes):
        sub_m = df[df["storage_mode"] == mode]
        clean_pass, warn_pass, failed = [], [], []
        for p, par in pairs:
            c, w, f = _counts_for_subset(sub_m[(sub_m["package_parallel"] == p) & (sub_m["test_parallel"] == par)])
            clean_pass.append(c)
            warn_pass.append(w)
            failed.append(f)
            max_tot = max(max_tot, c + w + f)
        ax.bar(x, clean_pass, label="Pass (0 prov/teardown errors)", color="#009E73", width=0.58)
        ax.bar(x, warn_pass, bottom=clean_pass, label="Pass with teardown/prov warnings", color="#E69F00", width=0.58)
        bottom2 = np.array(clean_pass) + np.array(warn_pass)
        ax.bar(x, failed, bottom=bottom2, label="Suite Failed (exit_code != 0)", color="#D55E00", width=0.58)
        for i, f_cnt in enumerate(failed):
            if f_cnt > 0:
                tot = clean_pass[i] + warn_pass[i] + f_cnt
                ax.text(i, tot + 0.15, f"F:{f_cnt}", ha="center", va="bottom", fontsize=8.5, fontweight="bold", color="#B22222")
        ax.set_ylabel("Runs (count)")
        ax.set_title(f"storage_mode = {mode} (n={len(sub_m)} runs)", fontsize=10.5)

    for ax in axes:
        ax.set_ylim(0, max_tot + 1.5)
    axes[0].legend(loc="upper right", ncol=3, frameon=True)
    axes[-1].set_xticks(x)
    axes[-1].set_xticklabels(tick_labels)
    axes[-1].set_xlabel("Concurrency Configuration (p<package_parallel>×<test_parallel>)")

    return _finalize_chart(
        fig, out_dir, "03_run_pass_fail_results", formats,
        title="Run-Level Pass / Warning / Fail Outcomes by Configuration",
        subtitle=f"{_controlled_summary(data.experiment_manifest)} | n={n_runs} measured runs",
        caveat="Warmups excluded. 'Pass with warnings' indicates exit_code=0 despite >=1 non-fatal timeout; F:<k> marks suite failures.",
    )


def chart_04_provisioning_phases(
    data: ExperimentData, results: AnalysisResults, out_dir: Path, formats: Iterable[str]
) -> list[Path]:
    pooled = results.pooled_provisioning
    configs = _config_order(results.measured_runs)
    phases = ["clone_connect_ms", "clone_exec_ms", "pool_create_ping_ms", "teardown_ms"]
    phase_labels = ["Clone Connect", "Clone Exec (CREATE DB)", "Pool Create + Ping", "Teardown (DROP DB)"]
    n_runs = len(results.measured_runs)
    n_obs = int(pooled[pooled["phase_metric"] == "total_provision_ms"]["n_obs"].sum())

    if not _is_dense(configs):
        cmap = _color_map(configs)
        fig, ax = plt.subplots(figsize=(10.0, 5.6))
        x = np.arange(len(phases))
        width = 0.75 / max(len(configs), 1)
        for i, cfg in enumerate(configs):
            meds, p95s = [], []
            for ph in phases:
                row = pooled[(pooled["config_label"] == cfg) & (pooled["phase_metric"] == ph)]
                if row.empty:
                    meds.append(0.0)
                    p95s.append(0.0)
                else:
                    r = row.iloc[0]
                    meds.append(r["median_ms"])
                    p95s.append(r["p95_ms"])
            offset = (i - (len(configs) - 1) / 2.0) * width
            ax.bar(x + offset, meds, width=width * 0.9, color=cmap[cfg], alpha=0.85, label=f"{cfg} (median bar, p95 ▲)")
            ax.scatter(x + offset, p95s, color="#111111", marker="^", s=32, zorder=4)
        ax.set_yscale("log")
        ax.set_xticks(x)
        ax.set_xticklabels(phase_labels)
        ax.set_ylabel("Phase Latency (ms, log scale)")
        ax.set_xlabel("Provisioning / Teardown Phase")
        ax.legend(loc="upper left", frameon=True)
        return _finalize_chart(
            fig, out_dir, "04_provisioning_phase_comparison", formats,
            title="Provisioning & Teardown Phase Latency Comparison (Median & p95)",
            subtitle=f"{_controlled_summary(data.experiment_manifest)} | n={n_runs} runs, N={n_obs} provision events",
            caveat="Bars show median latency; black triangles show p95 tail latency. Warmups excluded; failed/timeout events included.",
        )

    modes = sorted(pooled["storage_mode"].unique())
    pairs = _pp_pairs(pooled)
    x = np.arange(len(pairs))
    tick_labels = [f"p{p}×{par}" for p, par in pairs]
    fig, axes = plt.subplots(2, 2, figsize=(13.5, 8.2), sharex=True)
    for ax, ph, ph_title in zip(axes.flat, phases, phase_labels):
        sub_ph = pooled[pooled["phase_metric"] == ph]
        for mode in modes:
            color = STORAGE_COLORS.get(mode, "#333333")
            meds, p95s = [], []
            for p, par in pairs:
                row = sub_ph[(sub_ph["storage_mode"] == mode) & (sub_ph["package_parallel"] == p) & (sub_ph["test_parallel"] == par)]
                meds.append(float(row.iloc[0]["median_ms"]) if not row.empty else np.nan)
                p95s.append(float(row.iloc[0]["p95_ms"]) if not row.empty else np.nan)
            ax.plot(x, meds, marker="o", markersize=4, linewidth=1.8, color=color, label=f"{mode} median")
            ax.plot(x, p95s, marker="^", markersize=4, linewidth=1.4, linestyle="--", color=color, label=f"{mode} p95")
        ax.set_yscale("log")
        ax.set_title(ph_title, fontsize=10.5)
        ax.set_ylabel("Latency (ms, log)")
    for ax in axes[1]:
        ax.set_xticks(x)
        ax.set_xticklabels(tick_labels, rotation=35, ha="right")
        ax.set_xlabel("Concurrency (p<package_parallel>×<test_parallel>)")
    handles, labels = axes[0, 0].get_legend_handles_labels()
    fig.legend(handles, labels, loc="lower center", bbox_to_anchor=(0.5, 0.035), ncol=len(labels), frameon=True)

    return _finalize_chart(
        fig, out_dir, "04_provisioning_phase_comparison", formats,
        title="Provisioning & Teardown Phase Latency Comparison (Median & p95)",
        subtitle=f"{_controlled_summary(data.experiment_manifest)} | n={n_runs} runs, N={n_obs} provision events",
        caveat="Solid lines show median latency; dashed lines show p95 tail latency. Warmups excluded; failed/timeout events included.",
        top_rect=0.89,
        bottom_rect=0.10,
    )


def chart_05_checkpoint_duration(
    data: ExperimentData, results: AnalysisResults, out_dir: Path, formats: Iterable[str]
) -> list[Path]:
    cp = data.checkpoints_df
    m_cp = cp[~cp["is_warmup"]] if not cp.empty else cp
    configs = _config_order(results.measured_runs)
    rng = np.random.default_rng(7)

    if not _is_dense(configs):
        cmap = _color_map(configs)
        fig, ax = plt.subplots(figsize=(9.5, 5.4))
        positions = np.arange(len(configs))
        vals_by_cfg = [m_cp[m_cp["config_label"] == cfg]["total_ms"].dropna().to_numpy() for cfg in configs]
        bp = ax.boxplot(vals_by_cfg, positions=positions, widths=0.45, patch_artist=True, showfliers=False,
                        medianprops={"color": "#111111", "linewidth": 2})
        for patch, cfg in zip(bp["boxes"], configs):
            patch.set_facecolor(cmap[cfg])
            patch.set_alpha(0.4)
        for pos, cfg, vals in zip(positions, configs, vals_by_cfg):
            if len(vals) == 0:
                continue
            jitter = rng.uniform(-0.14, 0.14, size=len(vals))
            ax.scatter(pos + jitter, vals, color=cmap[cfg], alpha=0.45, s=14, zorder=3)
        ax.set_xticks(positions)
        ax.set_xticklabels([f"{c}\n(N={len(v)})" for c, v in zip(configs, vals_by_cfg)])
        ax.set_ylabel("Checkpoint Total Duration (ms)")
        ax.set_xlabel("Experiment Configuration")
        return _finalize_chart(
            fig, out_dir, "05_checkpoint_duration_distribution", formats,
            title="PostgreSQL Checkpoint Duration Distribution",
            subtitle=f"{_controlled_summary(data.experiment_manifest)} | n={len(results.measured_runs)} runs, N={len(m_cp)} checkpoints",
            caveat="Parsed from postgres.log checkpoint complete entries across measured runs (warmups excluded).",
        )

    modes = sorted(results.measured_runs["storage_mode"].unique())
    pairs = _pp_pairs(results.measured_runs)
    positions = np.arange(len(pairs))
    tick_labels = [f"p{p}×{par}" for p, par in pairs]
    fig, axes = plt.subplots(len(modes), 1, figsize=(12.5, 4.0 * len(modes)), sharex=True, sharey=True)
    if len(modes) == 1:
        axes = [axes]
    for ax, mode in zip(axes, modes):
        color = STORAGE_COLORS.get(mode, "#0072B2")
        sub_m = m_cp[m_cp["storage_mode"] == mode] if not m_cp.empty else m_cp
        vals_by_pair = [
            sub_m[(sub_m["package_parallel"] == p) & (sub_m["test_parallel"] == par)]["total_ms"].dropna().to_numpy()
            if not sub_m.empty else np.array([])
            for p, par in pairs
        ]
        bp = ax.boxplot(vals_by_pair, positions=positions, widths=0.5, patch_artist=True, showfliers=False,
                        medianprops={"color": "#111111", "linewidth": 2})
        for patch in bp["boxes"]:
            patch.set_facecolor(color)
            patch.set_alpha(0.35)
        for pos, vals in zip(positions, vals_by_pair):
            if len(vals) == 0:
                continue
            jitter = rng.uniform(-0.15, 0.15, size=len(vals))
            ax.scatter(pos + jitter, vals, color=color, alpha=0.25, s=8, zorder=3)
        ax.set_ylabel("Checkpoint Duration (ms)")
        ax.set_title(f"storage_mode = {mode} (N={len(sub_m)} checkpoints)", fontsize=10.5)
    axes[-1].set_xticks(positions)
    axes[-1].set_xticklabels(tick_labels)
    axes[-1].set_xlabel("Concurrency Configuration (p<package_parallel>×<test_parallel>)")

    return _finalize_chart(
        fig, out_dir, "05_checkpoint_duration_distribution", formats,
        title="PostgreSQL Checkpoint Duration Distribution",
        subtitle=f"{_controlled_summary(data.experiment_manifest)} | n={len(results.measured_runs)} runs, N={len(m_cp)} checkpoints",
        caveat="Parsed from postgres.log checkpoint complete entries across measured runs (warmups excluded).",
    )


def chart_06_checkpoint_sync(
    data: ExperimentData, results: AnalysisResults, out_dir: Path, formats: Iterable[str]
) -> list[Path]:
    cp = data.checkpoints_df
    m_cp = cp[~cp["is_warmup"]] if not cp.empty else cp
    per_run = results.per_run_pg
    configs = _config_order(results.measured_runs)

    if not _is_dense(configs):
        cmap = _color_map(configs)
        fig, (ax1, ax2) = plt.subplots(1, 2, figsize=(11.0, 5.2))
        positions = np.arange(len(configs))
        sync_vals = [m_cp[m_cp["config_label"] == cfg]["sync_ms"].dropna().to_numpy() for cfg in configs]
        bp1 = ax1.boxplot(sync_vals, positions=positions, widths=0.45, patch_artist=True, showfliers=True, medianprops={"color": "#111111", "linewidth": 2})
        for patch, cfg in zip(bp1["boxes"], configs):
            patch.set_facecolor(cmap[cfg])
            patch.set_alpha(0.5)
        ax1.set_xticks(positions)
        ax1.set_xticklabels(configs, rotation=15, ha="right")
        ax1.set_ylabel("Per-Checkpoint Sync Duration (ms)")
        ax1.set_title("Single Checkpoint Sync Time", fontsize=10)

        run_sync_vals = [per_run[per_run["config_label"] == cfg]["cp_total_sync_ms"].dropna().to_numpy() for cfg in configs]
        bp2 = ax2.boxplot(run_sync_vals, positions=positions, widths=0.45, patch_artist=True, showfliers=True, medianprops={"color": "#111111", "linewidth": 2})
        for patch, cfg in zip(bp2["boxes"], configs):
            patch.set_facecolor(cmap[cfg])
            patch.set_alpha(0.5)
        ax2.set_xticks(positions)
        ax2.set_xticklabels(configs, rotation=15, ha="right")
        ax2.set_ylabel("Total Checkpoint Sync Time per Run (ms)")
        ax2.set_title("Cumulative Sync Time per Run", fontsize=10)
        return _finalize_chart(
            fig, out_dir, "06_checkpoint_sync_duration", formats,
            title="PostgreSQL Checkpoint Synchronization Duration (fsync Impact)",
            subtitle=f"{_controlled_summary(data.experiment_manifest)} | n={len(results.measured_runs)} runs, N={len(m_cp)} checkpoints",
            caveat="Left: individual checkpoint sync_ms; Right: sum of sync_ms per run. Warmups excluded.",
        )

    modes = sorted(results.measured_runs["storage_mode"].unique())
    pairs = _pp_pairs(results.measured_runs)
    positions = np.arange(len(pairs))
    tick_labels = [f"p{p}×{par}" for p, par in pairs]
    fig, axes = plt.subplots(len(modes), 2, figsize=(13.5, 4.0 * len(modes)), sharex=True)
    if len(modes) == 1:
        axes = np.array([axes])
    for r_idx, mode in enumerate(modes):
        color = STORAGE_COLORS.get(mode, "#0072B2")
        sub_cp = m_cp[m_cp["storage_mode"] == mode] if not m_cp.empty else m_cp
        sub_run = per_run[per_run["storage_mode"] == mode]
        s_vals = [
            sub_cp[(sub_cp["package_parallel"] == p) & (sub_cp["test_parallel"] == par)]["sync_ms"].dropna().to_numpy()
            if not sub_cp.empty else np.array([])
            for p, par in pairs
        ]
        r_vals = [
            sub_run[(sub_run["package_parallel"] == p) & (sub_run["test_parallel"] == par)]["cp_total_sync_ms"].dropna().to_numpy()
            for p, par in pairs
        ]
        bp1 = axes[r_idx, 0].boxplot(s_vals, positions=positions, widths=0.5, patch_artist=True, showfliers=True, medianprops={"color": "#111111", "linewidth": 2})
        bp2 = axes[r_idx, 1].boxplot(r_vals, positions=positions, widths=0.5, patch_artist=True, showfliers=True, medianprops={"color": "#111111", "linewidth": 2})
        for patch in bp1["boxes"] + bp2["boxes"]:
            patch.set_facecolor(color)
            patch.set_alpha(0.45)
        axes[r_idx, 0].set_ylabel(f"{mode}\nSync (ms)")
        axes[r_idx, 1].set_ylabel(f"{mode}\nRun Total Sync (ms)")
        if r_idx == 0:
            axes[r_idx, 0].set_title("Single Checkpoint Sync Time", fontsize=10.5)
            axes[r_idx, 1].set_title("Cumulative Sync Time per Run", fontsize=10.5)
    for c_idx in range(2):
        axes[-1, c_idx].set_xticks(positions)
        axes[-1, c_idx].set_xticklabels(tick_labels, rotation=40, ha="right")
        axes[-1, c_idx].set_xlabel("Concurrency (p<package_parallel>×<test_parallel>)")

    return _finalize_chart(
        fig, out_dir, "06_checkpoint_sync_duration", formats,
        title="PostgreSQL Checkpoint Synchronization Duration (fsync Impact)",
        subtitle=f"{_controlled_summary(data.experiment_manifest)} | n={len(results.measured_runs)} runs, N={len(m_cp)} checkpoints",
        caveat="Left: individual checkpoint sync_ms; Right: sum of sync_ms per run. Warmups excluded.",
    )


def chart_07_wait_events(
    data: ExperimentData, results: AnalysisResults, out_dir: Path, formats: Iterable[str]
) -> list[Path]:
    we = results.wait_event_stats
    client_we = we[we["backend_class"] == "client"].copy() if not we.empty else pd.DataFrame()
    configs = _config_order(results.measured_runs)

    if not _is_dense(configs):
        fig, ax = plt.subplots(figsize=(10.5, 5.6))
        if client_we.empty:
            ax.text(0.5, 0.5, "No client wait-event samples recorded", ha="center", va="center")
        else:
            client_we["label"] = client_we["wait_event_type"] + ":" + client_we["wait_event"]
            top_labels = client_we.groupby("label")["sample_backend_count"].sum().sort_values(ascending=False).head(8).index.tolist()
            client_we["grouped_label"] = np.where(client_we["label"].isin(top_labels), client_we["label"], "Other")
            piv = client_we.groupby(["config_label", "grouped_label"])["pct_within_class"].sum().unstack(fill_value=0.0).reindex(configs)
            piv.plot(kind="barh", stacked=True, ax=ax, colormap="tab20", width=0.6)
            ax.set_xlabel("Share of Client Backend Samples (%)")
            ax.set_ylabel("Experiment Configuration")
            ax.set_xlim(0, 100)
            ax.legend(title="wait_event_type:wait_event", bbox_to_anchor=(1.02, 1), loc="upper left")
        return _finalize_chart(
            fig, out_dir, "07_pg_wait_event_distribution", formats,
            title="PostgreSQL Client Backend Wait-Event Distribution",
            subtitle=f"{_controlled_summary(data.experiment_manifest)} | 250ms pg_stat_activity samples across n={len(results.measured_runs)} runs",
            caveat="Excludes idle background workers (state='bg') so client contention and IO/Lock waits are visible.",
        )

    modes = sorted(results.measured_runs["storage_mode"].unique())
    pairs = _pp_pairs(results.measured_runs)
    pair_labels = [f"p{p}×{par}" for p, par in pairs]
    fig, axes = plt.subplots(1, len(modes), figsize=(13.5, 7.6), sharey=True)
    if len(modes) == 1:
        axes = [axes]

    if client_we.empty:
        for ax in axes:
            ax.text(0.5, 0.5, "No client wait-event samples recorded", ha="center", va="center")
    else:
        client_we["label"] = client_we["wait_event_type"] + ":" + client_we["wait_event"]
        top_labels = client_we.groupby("label")["sample_backend_count"].sum().sort_values(ascending=False).head(8).index.tolist()
        client_we["grouped_label"] = np.where(client_we["label"].isin(top_labels), client_we["label"], "Other")
        client_we["pair_label"] = "p" + client_we["package_parallel"].astype(str) + "×" + client_we["test_parallel"].astype(str)
        all_cols = sorted(client_we["grouped_label"].unique())
        cmap_tab = plt.get_cmap("tab20")
        col_colors = [cmap_tab(i % 20) for i in range(len(all_cols))]

        for ax, mode in zip(axes, modes):
            sub_m = client_we[client_we["storage_mode"] == mode]
            piv = (
                sub_m.groupby(["pair_label", "grouped_label"])["pct_within_class"]
                .sum()
                .unstack(fill_value=0.0)
                .reindex(index=pair_labels, columns=all_cols, fill_value=0.0)
            )
            piv.plot(kind="barh", stacked=True, ax=ax, color=col_colors, width=0.65, legend=False)
            ax.set_title(f"storage_mode = {mode}", fontsize=10.5)
            ax.set_xlabel("Share of Client Backend Samples (%)")
            ax.set_xlim(0, 100)
        axes[0].set_ylabel("Concurrency (p<package_parallel>×<test_parallel>)")
        handles, labels = axes[0].get_legend_handles_labels()
        fig.legend(handles, labels, title="wait_event_type:wait_event", loc="lower center", bbox_to_anchor=(0.5, 0.03), ncol=min(len(labels), 5), frameon=True)

    return _finalize_chart(
        fig, out_dir, "07_pg_wait_event_distribution", formats,
        title="PostgreSQL Client Backend Wait-Event Distribution",
        subtitle=f"{_controlled_summary(data.experiment_manifest)} | 250ms pg_stat_activity samples across n={len(results.measured_runs)} runs",
        caveat="Excludes idle background workers (state='bg') so client contention and IO/Lock waits are visible.",
        top_rect=0.89,
        bottom_rect=0.14,
    )


def chart_08_latency_vs_concurrency(
    data: ExperimentData, results: AnalysisResults, out_dir: Path, formats: Iterable[str]
) -> list[Path]:
    pooled = results.pooled_provisioning
    tot = pooled[pooled["phase_metric"] == "total_provision_ms"].copy()

    if not _has_aliased_concurrency(tot):
        fig, ax = plt.subplots(figsize=(9.5, 5.4))
        for mode, grp in tot.groupby("storage_mode"):
            grp = grp.sort_values("concurrency")
            color = STORAGE_COLORS.get(mode, "#333333")
            ax.plot(grp["concurrency"], grp["median_ms"], marker="o", linewidth=2, color=color, label=f"{mode} — Median (p50)")
            ax.plot(grp["concurrency"], grp["p95_ms"], marker="^", linestyle="--", linewidth=1.8, color=color, label=f"{mode} — p95")
        concs = sorted(tot["concurrency"].unique())
        ax.set_xticks(concs)
        ax.set_xticklabels([f"{c}\n(p={c//4},par=4)" if (c % 4 == 0 and len(tot["test_parallel"].unique()) == 1) else str(c) for c in concs])
        ax.set_xlabel("Effective Test Concurrency (package_parallel x test_parallel)")
        ax.set_ylabel("Provisioning Latency (ms)")
        ax.legend(loc="upper left", frameon=True)
        return _finalize_chart(
            fig, out_dir, "08_provisioning_latency_vs_concurrency", formats,
            title="Provisioning Latency (Median & p95) vs. Concurrency",
            subtitle=f"{_controlled_summary(data.experiment_manifest)} | n={len(results.measured_runs)} measured runs",
            caveat="Stage A tests 2 concurrency levels (8, 16) at fixed test_parallel=4; Stage B will populate the full grid.",
        )

    modes = sorted(tot["storage_mode"].unique())
    fig, axes = plt.subplots(len(modes), 2, figsize=(12.0, 4.4 * len(modes)))
    if len(modes) == 1:
        axes = np.array([axes])

    med_vmax = float(tot["median_ms"].max()) if not tot.empty else 1.0
    p95_vmax = float(tot["p95_ms"].max()) if not tot.empty else 1.0
    for r_idx, mode in enumerate(modes):
        sub_m = tot[tot["storage_mode"] == mode]
        g_med = sub_m.pivot(index="package_parallel", columns="test_parallel", values="median_ms").sort_index().sort_index(axis=1)
        g_p95 = sub_m.pivot(index="package_parallel", columns="test_parallel", values="p95_ms").sort_index().sort_index(axis=1)
        _draw_heatmap(axes[r_idx, 0], g_med, f"{mode} — Median (p50) Provisioning (ms)", "Median (ms)", vmin=0.0, vmax=med_vmax)
        _draw_heatmap(axes[r_idx, 1], g_p95, f"{mode} — Tail (p95) Provisioning (ms)", "p95 (ms)", vmin=0.0, vmax=p95_vmax)

    return _finalize_chart(
        fig, out_dir, "08_provisioning_latency_vs_concurrency", formats,
        title="Provisioning Latency (Median & p95) Across Concurrency Grid",
        subtitle=f"{_controlled_summary(data.experiment_manifest)} | n={len(results.measured_runs)} measured runs",
        caveat="2D grid separates package_parallel (-p) and test_parallel (-parallel) because distinct pairs share the same product.",
    )


def chart_09_peak_memory(
    data: ExperimentData, results: AnalysisResults, out_dir: Path, formats: Iterable[str]
) -> list[Path]:
    df = results.per_run_pg.copy()
    configs = _config_order(results.measured_runs)
    rng = np.random.default_rng(11)

    if not _is_dense(configs):
        cmap = _color_map(configs)
        fig, ax = plt.subplots(figsize=(9.5, 5.2))
        positions = np.arange(len(configs))
        mem_vals = [df[df["config_label"] == cfg]["peak_container_mem_mib"].dropna().to_numpy() for cfg in configs]
        bp = ax.boxplot(mem_vals, positions=positions, widths=0.45, patch_artist=True, showfliers=False, medianprops={"color": "#111111", "linewidth": 2})
        for patch, cfg in zip(bp["boxes"], configs):
            patch.set_facecolor(cmap[cfg])
            patch.set_alpha(0.4)
        for pos, cfg, vals in zip(positions, configs, mem_vals):
            if len(vals) == 0:
                continue
            jitter = rng.uniform(-0.12, 0.12, size=len(vals))
            ax.scatter(pos + jitter, vals, color=cmap[cfg], edgecolors="#111111", s=40, zorder=3)
        ax.set_xticks(positions)
        ax.set_xticklabels(configs)
        ax.set_ylabel("Peak Container Memory Usage (MiB)")
        ax.set_xlabel("Experiment Configuration")
        return _finalize_chart(
            fig, out_dir, "09_peak_memory_vs_storage_mode", formats,
            title="Peak PostgreSQL Container Memory Usage vs. Storage Mode",
            subtitle=f"{_controlled_summary(data.experiment_manifest)} | n={len(results.measured_runs)} measured runs",
            caveat="Measured via podman stats / manifest peak_container_mem_bytes (note: tmpfs pages count toward container memory).",
        )

    modes = sorted(results.measured_runs["storage_mode"].unique())
    pairs = _pp_pairs(results.measured_runs)
    positions = np.arange(len(pairs))
    tick_labels = [f"p{p}×{par}" for p, par in pairs]
    fig, axes = plt.subplots(len(modes), 1, figsize=(12.5, 4.0 * len(modes)), sharex=True, sharey=True)
    if len(modes) == 1:
        axes = [axes]
    for ax, mode in zip(axes, modes):
        color = STORAGE_COLORS.get(mode, "#0072B2")
        sub_m = df[df["storage_mode"] == mode]
        mem_vals = [
            sub_m[(sub_m["package_parallel"] == p) & (sub_m["test_parallel"] == par)]["peak_container_mem_mib"].dropna().to_numpy()
            for p, par in pairs
        ]
        bp = ax.boxplot(mem_vals, positions=positions, widths=0.5, patch_artist=True, showfliers=False, medianprops={"color": "#111111", "linewidth": 2})
        for patch in bp["boxes"]:
            patch.set_facecolor(color)
            patch.set_alpha(0.35)
        for pos, vals in zip(positions, mem_vals):
            if len(vals) == 0:
                continue
            jitter = rng.uniform(-0.14, 0.14, size=len(vals))
            ax.scatter(pos + jitter, vals, color=color, edgecolors="#111111", s=34, zorder=3)
        ax.set_ylabel("Peak Memory (MiB)")
        ax.set_title(f"storage_mode = {mode} (n={len(sub_m)} runs)", fontsize=10.5)
    axes[-1].set_xticks(positions)
    axes[-1].set_xticklabels(tick_labels)
    axes[-1].set_xlabel("Concurrency Configuration (p<package_parallel>×<test_parallel>)")

    return _finalize_chart(
        fig, out_dir, "09_peak_memory_vs_storage_mode", formats,
        title="Peak PostgreSQL Container Memory Usage vs. Storage Mode",
        subtitle=f"{_controlled_summary(data.experiment_manifest)} | n={len(results.measured_runs)} measured runs",
        caveat="Measured via podman stats / manifest peak_container_mem_bytes (note: tmpfs pages count toward container memory).",
    )


def chart_10_failure_rate_vs_concurrency(
    data: ExperimentData, results: AnalysisResults, out_dir: Path, formats: Iterable[str]
) -> list[Path]:
    rel = results.reliability_stats.copy()

    if not _has_aliased_concurrency(rel):
        fig, (ax1, ax2) = plt.subplots(1, 2, figsize=(11.0, 5.2))
        for mode, grp in rel.groupby("storage_mode"):
            grp = grp.sort_values("concurrency")
            color = STORAGE_COLORS.get(mode, "#333333")
            x = grp["concurrency"].to_numpy()
            y1 = grp["run_fail_rate"].to_numpy() * 100.0
            err1_lo = np.maximum(0.0, y1 - grp["run_fail_ci_low"].to_numpy() * 100.0)
            err1_hi = np.maximum(0.0, grp["run_fail_ci_high"].to_numpy() * 100.0 - y1)
            ax1.errorbar(x, y1, yerr=[err1_lo, err1_hi], marker="o", capsize=4, linewidth=2, color=color, label=mode)

            y2 = grp["teardown_fail_rate"].to_numpy() * 100.0
            err2_lo = np.maximum(0.0, y2 - grp["teardown_fail_ci_low"].to_numpy() * 100.0)
            err2_hi = np.maximum(0.0, grp["teardown_fail_ci_high"].to_numpy() * 100.0 - y2)
            ax2.errorbar(x, y2, yerr=[err2_lo, err2_hi], marker="s", capsize=4, linewidth=2, color=color, label=mode)

        concs = sorted(rel["concurrency"].unique())
        for ax, ylabel, subtitle_ax in [
            (ax1, "Full-Suite Failure Rate (%)", "Run-Level Suite Failure Rate (exit != 0)"),
            (ax2, "Teardown Timeout/Fail Rate (%)", "Per-Test Teardown Failure Rate"),
        ]:
            ax.set_xticks(concs)
            ax.set_xlabel("Effective Concurrency (package_parallel x test_parallel)")
            ax.set_ylabel(ylabel)
            ax.set_title(subtitle_ax, fontsize=10)
            ax.set_ylim(-2, None)
            ax.legend(loc="upper left", frameon=True)
        return _finalize_chart(
            fig, out_dir, "10_failure_rate_vs_concurrency", formats,
            title="Failure Rates vs. Concurrency (with Wilson 95% Confidence Intervals)",
            subtitle=f"{_controlled_summary(data.experiment_manifest)} | n={len(results.measured_runs)} measured runs",
            caveat="Error bars show Wilson 95% CIs. Wide intervals at run level reflect small sample size (n=10 runs/config).",
        )

    rel["run_fail_pct"] = rel["run_fail_rate"] * 100.0
    rel["td_fail_pct"] = rel["teardown_fail_rate"] * 100.0
    modes = sorted(rel["storage_mode"].unique())
    fig, axes = plt.subplots(len(modes), 2, figsize=(12.0, 4.4 * len(modes)))
    if len(modes) == 1:
        axes = np.array([axes])

    rf_vmax = max(float(rel["run_fail_pct"].max()), 1.0)
    tf_vmax = max(float(rel["td_fail_pct"].max()), 0.5)
    for r_idx, mode in enumerate(modes):
        sub_m = rel[rel["storage_mode"] == mode]
        g_rf = sub_m.pivot(index="package_parallel", columns="test_parallel", values="run_fail_pct").sort_index().sort_index(axis=1)
        g_tf = sub_m.pivot(index="package_parallel", columns="test_parallel", values="td_fail_pct").sort_index().sort_index(axis=1)
        _draw_heatmap(axes[r_idx, 0], g_rf, f"{mode} — Run Failure Rate (%)", "Run Fail (%)", fmt=".0f", vmin=0.0, vmax=rf_vmax)
        _draw_heatmap(axes[r_idx, 1], g_tf, f"{mode} — Teardown Failure Rate (%)", "Teardown Fail (%)", fmt=".2f", vmin=0.0, vmax=tf_vmax)

    return _finalize_chart(
        fig, out_dir, "10_failure_rate_vs_concurrency", formats,
        title="Suite & Teardown Failure Rates Across Concurrency Grid",
        subtitle=f"{_controlled_summary(data.experiment_manifest)} | n={len(results.measured_runs)} measured runs",
        caveat="2D grid separates package_parallel (-p) and test_parallel (-parallel); see tables/reliability_stats.csv for Wilson 95% CIs.",
    )


def generate_all_charts(
    data: ExperimentData,
    results: AnalysisResults,
    out_dir: Path,
    formats: Iterable[str] = ("svg", "png"),
) -> list[Path]:
    """Generate all 10 charts and return list of saved file paths."""
    _configure_style()
    out_dir.mkdir(parents=True, exist_ok=True)
    fmts = list(formats)
    saved: list[Path] = []
    for fn in [
        chart_01_ecdf_provisioning,
        chart_02_run_wall_clock,
        chart_03_run_pass_fail,
        chart_04_provisioning_phases,
        chart_05_checkpoint_duration,
        chart_06_checkpoint_sync,
        chart_07_wait_events,
        chart_08_latency_vs_concurrency,
        chart_09_peak_memory,
        chart_10_failure_rate_vs_concurrency,
    ]:
        saved.extend(fn(data, results, out_dir, fmts))
    return saved
