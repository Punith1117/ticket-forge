"""Reproducible SVG/PNG chart generation pipeline."""

from __future__ import annotations

from pathlib import Path
from typing import Iterable

import matplotlib

matplotlib.use("Agg")
import matplotlib.pyplot as plt
import numpy as np
import pandas as pd

from tf_analysis.loader import ExperimentData
from tf_analysis.stats import AnalysisResults

# Colorblind-safe palette (Okabe-Ito inspired)
CONFIG_PALETTE = [
    "#D55E00",  # vermilion (storage)
    "#CC79A7",  # reddish purple (storage high)
    "#0072B2",  # blue (tmpfs)
    "#009E73",  # bluish green (tmpfs high)
    "#E69F00",  # orange
    "#56B4E9",  # sky blue
    "#F0E442",  # yellow
    "#333333",  # dark grey
]

STORAGE_COLORS = {
    "storage": "#D55E00",
    "tmpfs": "#0072B2",
}


def _configure_style() -> None:
    plt.rcParams.update(
        {
            "font.family": "DejaVu Sans",
            "font.size": 9.5,
            "axes.titlesize": 11.5,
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
) -> list[Path]:
    fig.suptitle(title, x=0.02, y=0.98, ha="left", fontsize=12, fontweight="bold")
    fig.text(0.02, 0.935, subtitle, ha="left", va="top", fontsize=8.5, color="#333333")
    fig.text(0.02, 0.012, f"Caveat: {caveat}", ha="left", va="bottom", fontsize=7.5, color="#555555")
    fig.tight_layout(rect=(0.0, 0.04, 1.0, 0.91))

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


def _color_map(configs: list[str]) -> dict[str, str]:
    return {cfg: CONFIG_PALETTE[i % len(CONFIG_PALETTE)] for i, cfg in enumerate(configs)}


def chart_01_ecdf_provisioning(
    data: ExperimentData, results: AnalysisResults, out_dir: Path, formats: Iterable[str]
) -> list[Path]:
    prov = data.provisioning_df
    m_prov = prov[(~prov["is_warmup"]) & (prov["event_type"] == "provision")].dropna(
        subset=["total_provision_ms"]
    )
    configs = _config_order(results.measured_runs)
    cmap = _color_map(configs)
    n_runs = len(results.measured_runs)
    n_obs = len(m_prov)

    fig, ax = plt.subplots(figsize=(9.5, 5.5))
    for cfg in configs:
        vals = np.sort(m_prov[m_prov["config_label"] == cfg]["total_provision_ms"].to_numpy())
        if len(vals) == 0:
            continue
        y = np.arange(1, len(vals) + 1) / len(vals)
        ax.step(vals, y, where="post", label=f"{cfg} (N={len(vals)})", color=cmap[cfg], linewidth=1.8)

    ctrl = data.experiment_manifest.get("controlled") or {}
    ping_ms = float(ctrl.get("ping_timeout_s", 5)) * 1000.0
    setup_ms = float(ctrl.get("setup_timeout_s", 15)) * 1000.0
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


def chart_02_run_wall_clock(
    data: ExperimentData, results: AnalysisResults, out_dir: Path, formats: Iterable[str]
) -> list[Path]:
    df = results.measured_runs.copy()
    configs = _config_order(df)
    n_runs = len(df)

    fig, ax = plt.subplots(figsize=(9.5, 5.5))
    positions = np.arange(len(configs))
    data_by_cfg = [
        df[df["config_label"] == cfg]["wall_clock_ms"].to_numpy() / 1000.0 for cfg in configs
    ]
    bp = ax.boxplot(
        data_by_cfg,
        positions=positions,
        widths=0.45,
        patch_artist=True,
        showfliers=False,
        medianprops={"color": "#111111", "linewidth": 2},
    )
    cmap = _color_map(configs)
    for patch, cfg in zip(bp["boxes"], configs):
        patch.set_facecolor(cmap[cfg])
        patch.set_alpha(0.35)

    rng = np.random.default_rng(42)
    ok_plotted = False
    fail_plotted = False
    for pos, cfg in zip(positions, configs):
        sub = df[df["config_label"] == cfg]
        jitter = rng.uniform(-0.12, 0.12, size=len(sub))
        ok_mask = sub["exit_code"] == 0
        if ok_mask.any():
            ax.scatter(
                pos + jitter[ok_mask],
                sub.loc[ok_mask, "wall_clock_ms"] / 1000.0,
                color=cmap[cfg],
                edgecolors="#111111",
                s=45,
                zorder=3,
                label="Run passed (exit=0)" if not ok_plotted else None,
            )
            ok_plotted = True
        if (~ok_mask).any():
            ax.scatter(
                pos + jitter[~ok_mask],
                sub.loc[~ok_mask, "wall_clock_ms"] / 1000.0,
                color="#D62728",
                marker="X",
                s=75,
                zorder=4,
                label="Run failed (exit!=0)" if not fail_plotted else None,
            )
            fail_plotted = True

    ax.set_xticks(positions)
    ax.set_xticklabels(configs)
    ax.set_ylabel("Wall-Clock Run Duration (seconds)")
    ax.set_xlabel("Experiment Configuration")
    ax.legend(loc="upper left", frameon=True)

    return _finalize_chart(
        fig,
        out_dir,
        "02_run_wall_clock_repetitions",
        formats,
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

    clean_pass = []
    warn_pass = []
    failed = []
    for cfg in configs:
        sub = df[df["config_label"] == cfg]
        f_cnt = int((sub["exit_code"] != 0).sum())
        w_cnt = int(((sub["exit_code"] == 0) & ((sub["teardown_fail"] > 0) | (sub["provisioning_fail"] > 0))).sum())
        c_cnt = int(len(sub) - f_cnt - w_cnt)
        clean_pass.append(c_cnt)
        warn_pass.append(w_cnt)
        failed.append(f_cnt)

    x = np.arange(len(configs))
    fig, ax = plt.subplots(figsize=(9.5, 5.2))
    ax.bar(x, clean_pass, label="Pass (0 prov/teardown errors)", color="#009E73", width=0.55)
    ax.bar(x, warn_pass, bottom=clean_pass, label="Pass with teardown/prov warnings", color="#E69F00", width=0.55)
    bottom2 = np.array(clean_pass) + np.array(warn_pass)
    ax.bar(x, failed, bottom=bottom2, label="Suite Failed (exit_code != 0)", color="#D55E00", width=0.55)

    for i, cfg in enumerate(configs):
        tot = clean_pass[i] + warn_pass[i] + failed[i]
        ax.text(i, tot + 0.25, f"n={tot}\nfail={failed[i]}", ha="center", va="bottom", fontsize=8.5)

    ax.set_xticks(x)
    ax.set_xticklabels(configs)
    ax.set_ylabel("Number of Runs (count)")
    ax.set_xlabel("Experiment Configuration")
    ax.set_ylim(0, max([c + w + f for c, w, f in zip(clean_pass, warn_pass, failed)], default=1) + 2)
    ax.legend(loc="upper right", frameon=True)

    return _finalize_chart(
        fig,
        out_dir,
        "03_run_pass_fail_results",
        formats,
        title="Run-Level Pass / Warning / Fail Outcomes by Configuration",
        subtitle=f"{_controlled_summary(data.experiment_manifest)} | n={n_runs} measured runs",
        caveat="Warmups excluded. 'Pass with warnings' indicates exit_code=0 despite >=1 non-fatal teardown or provisioning timeout.",
    )


def chart_04_provisioning_phases(
    data: ExperimentData, results: AnalysisResults, out_dir: Path, formats: Iterable[str]
) -> list[Path]:
    pooled = results.pooled_provisioning
    configs = _config_order(results.measured_runs)
    phases = ["clone_connect_ms", "clone_exec_ms", "pool_create_ping_ms", "teardown_ms"]
    phase_labels = ["Clone Connect", "Clone Exec (CREATE DB)", "Pool Create + Ping", "Teardown (DROP DB)"]
    cmap = _color_map(configs)

    fig, ax = plt.subplots(figsize=(10.0, 5.6))
    x = np.arange(len(phases))
    width = 0.75 / max(len(configs), 1)

    for i, cfg in enumerate(configs):
        meds, q25s, q75s, p95s = [], [], [], []
        for ph in phases:
            row = pooled[(pooled["config_label"] == cfg) & (pooled["phase_metric"] == ph)]
            if row.empty:
                meds.append(0.0)
                q25s.append(0.0)
                q75s.append(0.0)
                p95s.append(0.0)
            else:
                r = row.iloc[0]
                meds.append(r["median_ms"])
                p95s.append(r["p95_ms"])
        offset = (i - (len(configs) - 1) / 2.0) * width
        bars = ax.bar(
            x + offset,
            meds,
            width=width * 0.9,
            color=cmap[cfg],
            alpha=0.85,
            label=f"{cfg} (median bar, p95 marker)",
        )
        ax.scatter(
            x + offset,
            p95s,
            color="#111111",
            marker="^",
            s=32,
            zorder=4,
        )

    ax.set_yscale("log")
    ax.set_xticks(x)
    ax.set_xticklabels(phase_labels)
    ax.set_ylabel("Phase Latency (ms, log scale)")
    ax.set_xlabel("Provisioning / Teardown Phase")
    ax.legend(loc="upper left", frameon=True)

    n_runs = len(results.measured_runs)
    n_obs = int(pooled[pooled["phase_metric"] == "total_provision_ms"]["n_obs"].sum())
    return _finalize_chart(
        fig,
        out_dir,
        "04_provisioning_phase_comparison",
        formats,
        title="Provisioning & Teardown Phase Latency Comparison (Median & p95)",
        subtitle=f"{_controlled_summary(data.experiment_manifest)} | n={n_runs} runs, N={n_obs} provision events",
        caveat="Bars show median latency; black triangles show p95 tail latency. Warmups excluded; failed/timeout events included.",
    )


def chart_05_checkpoint_duration(
    data: ExperimentData, results: AnalysisResults, out_dir: Path, formats: Iterable[str]
) -> list[Path]:
    cp = data.checkpoints_df
    m_cp = cp[~cp["is_warmup"]] if not cp.empty else cp
    configs = _config_order(results.measured_runs)
    cmap = _color_map(configs)

    fig, ax = plt.subplots(figsize=(9.5, 5.4))
    positions = np.arange(len(configs))
    vals_by_cfg = [
        m_cp[m_cp["config_label"] == cfg]["total_ms"].dropna().to_numpy() for cfg in configs
    ]
    bp = ax.boxplot(
        vals_by_cfg,
        positions=positions,
        widths=0.45,
        patch_artist=True,
        showfliers=False,
        medianprops={"color": "#111111", "linewidth": 2},
    )
    for patch, cfg in zip(bp["boxes"], configs):
        patch.set_facecolor(cmap[cfg])
        patch.set_alpha(0.4)

    rng = np.random.default_rng(7)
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
        fig,
        out_dir,
        "05_checkpoint_duration_distribution",
        formats,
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
        fig,
        out_dir,
        "06_checkpoint_sync_duration",
        formats,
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

    fig, ax = plt.subplots(figsize=(10.5, 5.6))
    if client_we.empty:
        ax.text(0.5, 0.5, "No client wait-event samples recorded", ha="center", va="center")
    else:
        client_we["label"] = client_we["wait_event_type"] + ":" + client_we["wait_event"]
        top_labels = (
            client_we.groupby("label")["sample_backend_count"]
            .sum()
            .sort_values(ascending=False)
            .head(8)
            .index.tolist()
        )
        client_we["grouped_label"] = np.where(
            client_we["label"].isin(top_labels), client_we["label"], "Other"
        )
        piv = (
            client_we.groupby(["config_label", "grouped_label"])["pct_within_class"]
            .sum()
            .unstack(fill_value=0.0)
            .reindex(configs)
        )
        piv.plot(kind="barh", stacked=True, ax=ax, colormap="tab20", width=0.6)
        ax.set_xlabel("Share of Client Backend Samples (%)")
        ax.set_ylabel("Experiment Configuration")
        ax.set_xlim(0, 100)
        ax.legend(title="wait_event_type:wait_event", bbox_to_anchor=(1.02, 1), loc="upper left")

    return _finalize_chart(
        fig,
        out_dir,
        "07_pg_wait_event_distribution",
        formats,
        title="PostgreSQL Client Backend Wait-Event Distribution",
        subtitle=f"{_controlled_summary(data.experiment_manifest)} | 250ms pg_stat_activity samples across n={len(results.measured_runs)} runs",
        caveat="Excludes idle background workers (state='bg') so client contention and IO/Lock waits are visible.",
    )


def chart_08_latency_vs_concurrency(
    data: ExperimentData, results: AnalysisResults, out_dir: Path, formats: Iterable[str]
) -> list[Path]:
    pooled = results.pooled_provisioning
    tot = pooled[pooled["phase_metric"] == "total_provision_ms"].copy()

    fig, ax = plt.subplots(figsize=(9.5, 5.4))
    for mode, grp in tot.groupby("storage_mode"):
        grp = grp.sort_values("concurrency")
        color = STORAGE_COLORS.get(mode, "#333333")
        ax.plot(
            grp["concurrency"],
            grp["median_ms"],
            marker="o",
            linewidth=2,
            color=color,
            label=f"{mode} — Median (p50)",
        )
        ax.plot(
            grp["concurrency"],
            grp["p95_ms"],
            marker="^",
            linestyle="--",
            linewidth=1.8,
            color=color,
            label=f"{mode} — p95",
        )

    concs = sorted(tot["concurrency"].unique())
    ax.set_xticks(concs)
    ax.set_xticklabels([f"{c}\n(p={c//4},par=4)" if (c % 4 == 0 and len(tot['test_parallel'].unique()) == 1) else str(c) for c in concs])
    ax.set_xlabel("Effective Test Concurrency (package_parallel x test_parallel)")
    ax.set_ylabel("Provisioning Latency (ms)")
    ax.legend(loc="upper left", frameon=True)

    return _finalize_chart(
        fig,
        out_dir,
        "08_provisioning_latency_vs_concurrency",
        formats,
        title="Provisioning Latency (Median & p95) vs. Concurrency",
        subtitle=f"{_controlled_summary(data.experiment_manifest)} | n={len(results.measured_runs)} measured runs",
        caveat="Stage A tests 2 concurrency levels (8, 16) at fixed test_parallel=4; Stage B will populate the full grid.",
    )


def chart_09_peak_memory(
    data: ExperimentData, results: AnalysisResults, out_dir: Path, formats: Iterable[str]
) -> list[Path]:
    df = results.per_run_pg.copy()
    configs = _config_order(results.measured_runs)
    cmap = _color_map(configs)

    fig, ax = plt.subplots(figsize=(9.5, 5.2))
    positions = np.arange(len(configs))
    mem_vals = [df[df["config_label"] == cfg]["peak_container_mem_mib"].dropna().to_numpy() for cfg in configs]
    bp = ax.boxplot(mem_vals, positions=positions, widths=0.45, patch_artist=True, showfliers=False, medianprops={"color": "#111111", "linewidth": 2})
    for patch, cfg in zip(bp["boxes"], configs):
        patch.set_facecolor(cmap[cfg])
        patch.set_alpha(0.4)

    rng = np.random.default_rng(11)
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
        fig,
        out_dir,
        "09_peak_memory_vs_storage_mode",
        formats,
        title="Peak PostgreSQL Container Memory Usage vs. Storage Mode",
        subtitle=f"{_controlled_summary(data.experiment_manifest)} | n={len(results.measured_runs)} measured runs",
        caveat="Measured via podman stats / manifest peak_container_mem_bytes (note: tmpfs pages count toward container memory).",
    )


def chart_10_failure_rate_vs_concurrency(
    data: ExperimentData, results: AnalysisResults, out_dir: Path, formats: Iterable[str]
) -> list[Path]:
    rel = results.reliability_stats.copy()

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
        fig,
        out_dir,
        "10_failure_rate_vs_concurrency",
        formats,
        title="Failure Rates vs. Concurrency (with Wilson 95% Confidence Intervals)",
        subtitle=f"{_controlled_summary(data.experiment_manifest)} | n={len(results.measured_runs)} measured runs",
        caveat="Error bars show Wilson 95% CIs. Wide intervals at run level reflect small sample size (n=10 runs/config).",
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
