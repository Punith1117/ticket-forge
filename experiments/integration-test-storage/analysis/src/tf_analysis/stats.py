"""Statistical analysis engine for integration-test storage experiments."""

from __future__ import annotations

import math
from dataclasses import dataclass
from typing import Callable

import numpy as np
import pandas as pd

from tf_analysis.loader import ExperimentData

CONFIG_COLS = [
    "storage_mode",
    "package_parallel",
    "test_parallel",
    "concurrency",
    "config_label",
]


def wilson_ci(k: int, n: int, z: float = 1.959963984540054) -> tuple[float, float, float]:
    """Return (proportion, ci_low, ci_high) using the Wilson score interval."""
    if n <= 0:
        return (float("nan"), float("nan"), float("nan"))
    p = k / n
    denom = 1.0 + (z * z) / n
    center = (p + (z * z) / (2.0 * n)) / denom
    half = (z * math.sqrt((p * (1.0 - p) + (z * z) / (4.0 * n)) / n)) / denom
    return (p, max(0.0, center - half), min(1.0, center + half))


def bootstrap_ci(
    values: np.ndarray,
    stat_fn: Callable[[np.ndarray], float],
    n_boot: int = 2000,
    seed: int = 42,
) -> tuple[float, float]:
    """Non-parametric percentile bootstrap 95% CI for a 1D array."""
    clean = values[~np.isnan(values)]
    if len(clean) < 2:
        return (float("nan"), float("nan"))
    rng = np.random.default_rng(seed)
    idx = rng.integers(0, len(clean), size=(n_boot, len(clean)))
    stats = np.array([stat_fn(clean[row]) for row in idx], dtype=float)
    return (float(np.percentile(stats, 2.5)), float(np.percentile(stats, 97.5)))


def cluster_bootstrap_ci(
    df: pd.DataFrame,
    cluster_col: str,
    value_col: str,
    stat_fn: Callable[[np.ndarray], float],
    n_boot: int = 1000,
    seed: int = 42,
) -> tuple[float, float]:
    """Cluster-bootstrap 95% CI resampling whole runs (clusters) with replacement."""
    sub = df[[cluster_col, value_col]].dropna()
    clusters = sub[cluster_col].unique()
    if len(clusters) < 2:
        return (float("nan"), float("nan"))
    grouped = {cid: grp[value_col].to_numpy(dtype=float) for cid, grp in sub.groupby(cluster_col)}
    rng = np.random.default_rng(seed)
    stats = np.empty(n_boot, dtype=float)
    for i in range(n_boot):
        sampled_ids = rng.choice(clusters, size=len(clusters), replace=True)
        pooled = np.concatenate([grouped[cid] for cid in sampled_ids])
        stats[i] = stat_fn(pooled)
    return (float(np.percentile(stats, 2.5)), float(np.percentile(stats, 97.5)))


def _distribution_summary(values: np.ndarray) -> dict[str, float]:
    """Compute distribution metrics without collapsing to averages alone."""
    clean = values[~np.isnan(values)]
    n = len(clean)
    if n == 0:
        return {
            "count": 0,
            "mean": float("nan"),
            "median": float("nan"),
            "std": float("nan"),
            "iqr": float("nan"),
            "min": float("nan"),
            "p50": float("nan"),
            "p90": float("nan"),
            "p95": float("nan"),
            "p99": float("nan"),
            "max": float("nan"),
            "cv_pct": float("nan"),
        }
    mean_v = float(np.mean(clean))
    std_v = float(np.std(clean, ddof=1)) if n > 1 else 0.0
    q25, q50, q75, p90, p95, p99 = np.percentile(clean, [25, 50, 75, 90, 95, 99])
    return {
        "count": int(n),
        "mean": mean_v,
        "median": float(q50),
        "std": std_v,
        "iqr": float(q75 - q25),
        "min": float(np.min(clean)),
        "p50": float(q50),
        "p90": float(p90),
        "p95": float(p95),
        "p99": float(p99),
        "max": float(np.max(clean)),
        "cv_pct": float((std_v / mean_v) * 100.0) if mean_v > 0 else float("nan"),
    }


def compute_run_stats(runs_df: pd.DataFrame, success_only: bool = False) -> pd.DataFrame:
    """Compute run-level statistics grouped by experiment configuration."""
    df = runs_df[runs_df["exit_code"] == 0] if success_only else runs_df
    if df.empty:
        return pd.DataFrame()

    rows = []
    for keys, grp in df.groupby(CONFIG_COLS, sort=True):
        meta = dict(zip(CONFIG_COLS, keys))
        n_runs = len(grp)
        n_success = int((grp["exit_code"] == 0).sum())
        n_failed = int((grp["exit_code"] != 0).sum())
        fail_rate, fail_ci_lo, fail_ci_hi = wilson_ci(n_failed, n_runs)

        wc = _distribution_summary(grp["wall_clock_ms"].to_numpy(dtype=float))
        wc_med_lo, wc_med_hi = bootstrap_ci(
            grp["wall_clock_ms"].to_numpy(dtype=float), np.median
        )
        gt = _distribution_summary(grp["go_test_ms"].to_numpy(dtype=float))

        rows.append(
            {
                **meta,
                "n_runs": n_runs,
                "n_success": n_success,
                "n_failed": n_failed,
                "failure_rate": fail_rate,
                "failure_ci_low": fail_ci_lo,
                "failure_ci_high": fail_ci_hi,
                "wall_mean_ms": wc["mean"],
                "wall_median_ms": wc["median"],
                "wall_median_ci_low_ms": wc_med_lo,
                "wall_median_ci_high_ms": wc_med_hi,
                "wall_std_ms": wc["std"],
                "wall_iqr_ms": wc["iqr"],
                "wall_min_ms": wc["min"],
                "wall_p50_ms": wc["p50"],
                "wall_p90_ms": wc["p90"],
                "wall_p95_ms": wc["p95"],
                "wall_p99_ms": wc["p99"],
                "wall_max_ms": wc["max"],
                "wall_cv_pct": wc["cv_pct"],
                "go_test_mean_ms": gt["mean"],
                "go_test_median_ms": gt["median"],
                "go_test_std_ms": gt["std"],
                "go_test_p90_ms": gt["p90"],
                "go_test_p95_ms": gt["p95"],
                "go_test_max_ms": gt["max"],
            }
        )
    return pd.DataFrame(rows)


def compute_per_run_provisioning(prov_df: pd.DataFrame) -> pd.DataFrame:
    """Compute within-run provisioning & teardown summaries (1 row per run_id)."""
    if prov_df.empty:
        return pd.DataFrame()

    rows = []
    for keys, grp in prov_df.groupby(["run_id", "is_warmup", *CONFIG_COLS], sort=False):
        run_id, is_warmup, *cfg_vals = keys
        meta = dict(zip(CONFIG_COLS, cfg_vals))

        prov = grp[grp["event_type"] == "provision"]
        td = grp[grp["event_type"] == "teardown"]

        p_vals = prov["total_provision_ms"].dropna().to_numpy(dtype=float)
        p_sum = _distribution_summary(p_vals)

        td_vals = td["teardown_ms"].dropna().to_numpy(dtype=float)
        td_sum = _distribution_summary(td_vals)

        rows.append(
            {
                "run_id": run_id,
                "is_warmup": is_warmup,
                **meta,
                "n_provision": len(prov),
                "n_provision_ok": int(prov["success"].sum()) if not prov.empty else 0,
                "n_provision_fail": int((~prov["success"]).sum()) if not prov.empty else 0,
                "prov_mean_ms": p_sum["mean"],
                "prov_median_ms": p_sum["median"],
                "prov_std_ms": p_sum["std"],
                "prov_p90_ms": p_sum["p90"],
                "prov_p95_ms": p_sum["p95"],
                "prov_p99_ms": p_sum["p99"],
                "prov_max_ms": p_sum["max"],
                "n_teardown": len(td),
                "n_teardown_ok": int(td["success"].sum()) if not td.empty else 0,
                "n_teardown_fail": int((~td["success"]).sum()) if not td.empty else 0,
                "teardown_mean_ms": td_sum["mean"],
                "teardown_median_ms": td_sum["median"],
                "teardown_p95_ms": td_sum["p95"],
                "teardown_max_ms": td_sum["max"],
            }
        )
    return pd.DataFrame(rows)


def compute_two_stage_provisioning(per_run_prov_df: pd.DataFrame) -> pd.DataFrame:
    """Summarize per-run provisioning distributions across runs (run-first aggregation)."""
    if per_run_prov_df.empty:
        return pd.DataFrame()

    rows = []
    for keys, grp in per_run_prov_df.groupby(CONFIG_COLS, sort=True):
        meta = dict(zip(CONFIG_COLS, keys))
        med = _distribution_summary(grp["prov_median_ms"].to_numpy(dtype=float))
        p95 = _distribution_summary(grp["prov_p95_ms"].to_numpy(dtype=float))
        mx = _distribution_summary(grp["prov_max_ms"].to_numpy(dtype=float))
        rows.append(
            {
                **meta,
                "n_runs": len(grp),
                "median_of_run_medians_ms": med["median"],
                "mean_of_run_medians_ms": med["mean"],
                "between_run_median_std_ms": med["std"],
                "between_run_median_min_ms": med["min"],
                "between_run_median_max_ms": med["max"],
                "median_of_run_p95_ms": p95["median"],
                "mean_of_run_p95_ms": p95["mean"],
                "between_run_p95_std_ms": p95["std"],
                "max_of_run_max_ms": mx["max"],
            }
        )
    return pd.DataFrame(rows)


def compute_pooled_provisioning_stats(prov_df: pd.DataFrame) -> pd.DataFrame:
    """Compute pooled phase-specific latency distributions with cluster-bootstrap CIs."""
    if prov_df.empty:
        return pd.DataFrame()

    phase_specs = [
        ("provision", "total_provision_ms"),
        ("provision", "clone_connect_ms"),
        ("provision", "clone_exec_ms"),
        ("provision", "pool_create_ping_ms"),
        ("teardown", "teardown_ms"),
    ]

    rows = []
    for keys, grp in prov_df.groupby(CONFIG_COLS, sort=True):
        meta = dict(zip(CONFIG_COLS, keys))
        for ev_type, col in phase_specs:
            sub = grp[grp["event_type"] == ev_type]
            vals = sub[col].dropna().to_numpy(dtype=float)
            s = _distribution_summary(vals)
            med_lo, med_hi = cluster_bootstrap_ci(sub, "run_id", col, np.median)
            p95_lo, p95_hi = cluster_bootstrap_ci(
                sub, "run_id", col, lambda a: float(np.percentile(a, 95))
            )
            n_obs = len(sub)
            n_ok = int(sub["success"].sum()) if n_obs else 0
            n_fail = int((~sub["success"]).sum()) if n_obs else 0
            rows.append(
                {
                    **meta,
                    "event_type": ev_type,
                    "phase_metric": col,
                    "n_obs": n_obs,
                    "n_ok": n_ok,
                    "n_fail": n_fail,
                    "mean_ms": s["mean"],
                    "median_ms": s["median"],
                    "median_ci_low_ms": med_lo,
                    "median_ci_high_ms": med_hi,
                    "std_ms": s["std"],
                    "iqr_ms": s["iqr"],
                    "min_ms": s["min"],
                    "p50_ms": s["p50"],
                    "p90_ms": s["p90"],
                    "p95_ms": s["p95"],
                    "p95_ci_low_ms": p95_lo,
                    "p95_ci_high_ms": p95_hi,
                    "p99_ms": s["p99"],
                    "max_ms": s["max"],
                }
            )
    return pd.DataFrame(rows)


def compute_failure_breakdown(prov_df: pd.DataFrame) -> pd.DataFrame:
    """Break down provisioning/teardown failures by phase and error_category."""
    if prov_df.empty:
        return pd.DataFrame()
    failed = prov_df[~prov_df["success"]].copy()
    if failed.empty:
        return pd.DataFrame(
            columns=[*CONFIG_COLS, "event_type", "error_category", "error_message", "fail_count"]
        )
    failed["error_category"] = failed["error_category"].fillna("uncategorized")
    failed["error_message"] = failed["error_message"].fillna("")
    return (
        failed.groupby(
            [*CONFIG_COLS, "event_type", "error_category", "error_message"], dropna=False
        )
        .size()
        .reset_index(name="fail_count")
        .sort_values([*CONFIG_COLS, "fail_count"], ascending=[True, True, True, True, True, False])
        .reset_index(drop=True)
    )


def compute_per_run_pg_stats(
    runs_df: pd.DataFrame,
    checkpoints_df: pd.DataFrame,
    activity_samples_df: pd.DataFrame,
    resources_df: pd.DataFrame,
) -> pd.DataFrame:
    """Compute per-run PostgreSQL checkpoint, activity concurrency, and memory metrics."""
    rows = []
    for _, run in runs_df.iterrows():
        rid = run["run_id"]
        cp = (
            checkpoints_df[checkpoints_df["run_id"] == rid]
            if not checkpoints_df.empty
            else pd.DataFrame()
        )
        act = (
            activity_samples_df[activity_samples_df["run_id"] == rid]
            if not activity_samples_df.empty
            else pd.DataFrame()
        )
        res = (
            resources_df[resources_df["run_id"] == rid]
            if not resources_df.empty
            else pd.DataFrame()
        )

        cp_tot = _distribution_summary(
            cp["total_ms"].to_numpy(dtype=float) if not cp.empty else np.array([])
        )
        cp_sync = _distribution_summary(
            cp["sync_ms"].to_numpy(dtype=float) if not cp.empty else np.array([])
        )

        peak_mem_bytes = run.get("peak_container_mem_bytes")
        if pd.isna(peak_mem_bytes) and not res.empty:
            peak_mem_bytes = res["container_mem_bytes"].max()

        rows.append(
            {
                "run_id": rid,
                "is_warmup": run["is_warmup"],
                **{c: run[c] for c in CONFIG_COLS},
                "checkpoint_count": int(len(cp)),
                "cp_total_duration_ms": float(cp["total_ms"].sum()) if not cp.empty else 0.0,
                "cp_mean_ms": cp_tot["mean"],
                "cp_median_ms": cp_tot["median"],
                "cp_max_ms": cp_tot["max"],
                "cp_total_sync_ms": float(cp["sync_ms"].sum()) if not cp.empty else 0.0,
                "cp_sync_mean_ms": cp_sync["mean"],
                "cp_sync_median_ms": cp_sync["median"],
                "cp_sync_max_ms": cp_sync["max"],
                "cp_longest_sync_ms": float(cp["longest_sync_ms"].max()) if not cp.empty else 0.0,
                "cp_stat_num_done": run.get("cp_stat_num_done"),
                "cp_stat_sync_ms": run.get("cp_stat_sync_ms"),
                "peak_total_conns": int(act["total_conns"].max()) if not act.empty else 0,
                "peak_active_backends": int(act["active"].max()) if not act.empty else 0,
                "peak_waiting_backends": int(act["waiting"].max()) if not act.empty else 0,
                "peak_clones_active": int(act["clones_active"].max()) if not act.empty else 0,
                "peak_drops_active": int(act["drops_active"].max()) if not act.empty else 0,
                "peak_container_mem_mib": (
                    float(peak_mem_bytes) / (1024.0 * 1024.0)
                    if pd.notna(peak_mem_bytes)
                    else float("nan")
                ),
                "min_host_mem_avail_mib": (
                    float(res["host_mem_avail_bytes"].min()) / (1024.0 * 1024.0)
                    if not res.empty
                    else float("nan")
                ),
                "max_host_swap_used_mib": (
                    float(res["host_swap_used_bytes"].max()) / (1024.0 * 1024.0)
                    if not res.empty
                    else float("nan")
                ),
            }
        )
    return pd.DataFrame(rows)


def compute_pg_config_stats(
    per_run_pg_df: pd.DataFrame, checkpoints_df: pd.DataFrame
) -> pd.DataFrame:
    """Aggregate PostgreSQL checkpoint, concurrency, and memory metrics by configuration."""
    if per_run_pg_df.empty:
        return pd.DataFrame()

    rows = []
    for keys, grp in per_run_pg_df.groupby(CONFIG_COLS, sort=True):
        meta = dict(zip(CONFIG_COLS, keys))
        cp_cfg = (
            checkpoints_df[checkpoints_df["config_label"] == meta["config_label"]]
            if not checkpoints_df.empty
            else pd.DataFrame()
        )
        cp_tot = _distribution_summary(
            cp_cfg["total_ms"].to_numpy(dtype=float) if not cp_cfg.empty else np.array([])
        )
        cp_sync = _distribution_summary(
            cp_cfg["sync_ms"].to_numpy(dtype=float) if not cp_cfg.empty else np.array([])
        )
        rows.append(
            {
                **meta,
                "n_runs": len(grp),
                "total_checkpoints": int(grp["checkpoint_count"].sum()),
                "mean_checkpoints_per_run": float(grp["checkpoint_count"].mean()),
                "cp_duration_mean_ms": cp_tot["mean"],
                "cp_duration_median_ms": cp_tot["median"],
                "cp_duration_p95_ms": cp_tot["p95"],
                "cp_duration_max_ms": cp_tot["max"],
                "cp_total_duration_mean_per_run_ms": float(grp["cp_total_duration_ms"].mean()),
                "cp_sync_mean_ms": cp_sync["mean"],
                "cp_sync_median_ms": cp_sync["median"],
                "cp_sync_p95_ms": cp_sync["p95"],
                "cp_sync_max_ms": cp_sync["max"],
                "cp_total_sync_mean_per_run_ms": float(grp["cp_total_sync_ms"].mean()),
                "peak_total_conns_max": int(grp["peak_total_conns"].max()),
                "peak_total_conns_median": float(grp["peak_total_conns"].median()),
                "peak_active_backends_max": int(grp["peak_active_backends"].max()),
                "peak_active_backends_median": float(grp["peak_active_backends"].median()),
                "peak_clones_active_max": int(grp["peak_clones_active"].max()),
                "peak_drops_active_max": int(grp["peak_drops_active"].max()),
                "peak_container_mem_median_mib": float(grp["peak_container_mem_mib"].median()),
                "peak_container_mem_max_mib": float(grp["peak_container_mem_mib"].max()),
                "max_host_swap_used_mib": float(grp["max_host_swap_used_mib"].max()),
            }
        )
    return pd.DataFrame(rows)


def compute_wait_event_stats(wait_events_df: pd.DataFrame) -> pd.DataFrame:
    """Aggregate PostgreSQL wait-event samples by config, separating background vs client."""
    if wait_events_df.empty:
        return pd.DataFrame()
    df = wait_events_df.copy()
    df["backend_class"] = np.where(df["state"] == "bg", "background", "client")
    agg = (
        df.groupby([*CONFIG_COLS, "backend_class", "state", "wait_event_type", "wait_event"])["count"]
        .sum()
        .reset_index(name="sample_backend_count")
    )
    totals = agg.groupby(["config_label", "backend_class"])["sample_backend_count"].transform("sum")
    agg["pct_within_class"] = np.where(
        totals > 0, (agg["sample_backend_count"] / totals) * 100.0, 0.0
    )
    return agg.sort_values(
        ["config_label", "backend_class", "sample_backend_count"],
        ascending=[True, True, False],
    ).reset_index(drop=True)


def compute_reliability_stats(runs_df: pd.DataFrame, prov_df: pd.DataFrame) -> pd.DataFrame:
    """Compute reliability rates and Wilson 95% CIs by configuration."""
    if runs_df.empty:
        return pd.DataFrame()

    rows = []
    for keys, grp in runs_df.groupby(CONFIG_COLS, sort=True):
        meta = dict(zip(CONFIG_COLS, keys))
        n_runs = len(grp)
        n_run_fail = int((grp["exit_code"] != 0).sum())
        run_fail_rate, run_fail_lo, run_fail_hi = wilson_ci(n_run_fail, n_runs)

        prov_tot = int(grp["provisioning_total"].sum())
        prov_fail = int(grp["provisioning_fail"].sum())
        pool_fail = int(grp["pool_ping_fail"].sum())
        td_fail_manifest = int(grp["teardown_fail"].sum())

        prov_cfg = (
            prov_df[prov_df["config_label"] == meta["config_label"]]
            if not prov_df.empty
            else pd.DataFrame()
        )
        td_tot = (
            int((prov_cfg["event_type"] == "teardown").sum())
            if not prov_cfg.empty
            else prov_tot
        )

        pf_rate, pf_lo, pf_hi = wilson_ci(prov_fail, prov_tot)
        pt_rate, pt_lo, pt_hi = wilson_ci(pool_fail, prov_tot)
        tf_rate, tf_lo, tf_hi = wilson_ci(td_fail_manifest, td_tot)

        rows.append(
            {
                **meta,
                "n_runs": n_runs,
                "run_fail_count": n_run_fail,
                "run_fail_rate": run_fail_rate,
                "run_fail_ci_low": run_fail_lo,
                "run_fail_ci_high": run_fail_hi,
                "provisioning_total": prov_tot,
                "provisioning_fail_count": prov_fail,
                "provisioning_fail_rate": pf_rate,
                "provisioning_fail_ci_low": pf_lo,
                "provisioning_fail_ci_high": pf_hi,
                "pool_timeout_count": pool_fail,
                "pool_timeout_rate": pt_rate,
                "pool_timeout_ci_low": pt_lo,
                "pool_timeout_ci_high": pt_hi,
                "teardown_total": td_tot,
                "teardown_fail_count": td_fail_manifest,
                "teardown_fail_rate": tf_rate,
                "teardown_fail_ci_low": tf_lo,
                "teardown_fail_ci_high": tf_hi,
            }
        )
    return pd.DataFrame(rows)


@dataclass
class AnalysisResults:
    """Container for all computed statistical tables."""

    measured_runs: pd.DataFrame
    warmup_runs: pd.DataFrame
    run_stats_all: pd.DataFrame
    run_stats_success_only: pd.DataFrame
    per_run_provisioning: pd.DataFrame
    two_stage_provisioning: pd.DataFrame
    pooled_provisioning: pd.DataFrame
    failure_breakdown: pd.DataFrame
    per_run_pg: pd.DataFrame
    pg_config_stats: pd.DataFrame
    wait_event_stats: pd.DataFrame
    reliability_stats: pd.DataFrame


def analyze_experiment(data: ExperimentData) -> AnalysisResults:
    """Run full statistical analysis on loaded ExperimentData."""
    runs_df = data.runs_df
    measured_runs = runs_df[~runs_df["is_warmup"]].copy()
    warmup_runs = runs_df[runs_df["is_warmup"]].copy()

    def _filter_measured(df: pd.DataFrame) -> pd.DataFrame:
        if df.empty:
            return df
        return df[~df["is_warmup"]].copy()

    m_prov = _filter_measured(data.provisioning_df)
    m_cp = _filter_measured(data.checkpoints_df)
    m_act = _filter_measured(data.activity_samples_df)
    m_wait = _filter_measured(data.wait_events_df)
    m_res = _filter_measured(data.resources_df)

    per_run_prov = compute_per_run_provisioning(m_prov)
    per_run_pg = compute_per_run_pg_stats(measured_runs, m_cp, m_act, m_res)

    return AnalysisResults(
        measured_runs=measured_runs,
        warmup_runs=warmup_runs,
        run_stats_all=compute_run_stats(measured_runs, success_only=False),
        run_stats_success_only=compute_run_stats(measured_runs, success_only=True),
        per_run_provisioning=per_run_prov,
        two_stage_provisioning=compute_two_stage_provisioning(per_run_prov),
        pooled_provisioning=compute_pooled_provisioning_stats(m_prov),
        failure_breakdown=compute_failure_breakdown(m_prov),
        per_run_pg=per_run_pg,
        pg_config_stats=compute_pg_config_stats(per_run_pg, m_cp),
        wait_event_stats=compute_wait_event_stats(m_wait),
        reliability_stats=compute_reliability_stats(measured_runs, m_prov),
    )
