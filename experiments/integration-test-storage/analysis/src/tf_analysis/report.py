"""Markdown report and CSV table exporter."""

from __future__ import annotations

from pathlib import Path

import pandas as pd

from tf_analysis.loader import ExperimentData
from tf_analysis.stats import AnalysisResults


def _df_to_markdown(df: pd.DataFrame, float_fmt: str = ".2f") -> str:
    """Format a DataFrame as a GitHub-flavored Markdown table without extra deps."""
    if df.empty:
        return "_No rows._"
    cols = list(df.columns)
    header = "| " + " | ".join(str(c) for c in cols) + " |"
    sep = "| " + " | ".join("---" for _ in cols) + " |"
    lines = [header, sep]
    for _, row in df.iterrows():
        cells = []
        for c in cols:
            v = row[c]
            if pd.isna(v):
                cells.append("—")
            elif isinstance(v, (float,)) and not isinstance(v, bool):
                cells.append(format(v, float_fmt))
            else:
                s = str(v).replace("\r", " ").replace("\n", " ").replace("\t", " ").replace("|", "\\|")
                cells.append(" ".join(s.split()))
        lines.append("| " + " | ".join(cells) + " |")
    return "\n".join(lines)


def export_tables(results: AnalysisResults, tables_dir: Path) -> list[Path]:
    """Write all preserved run-level and aggregated statistical tables to CSV."""
    tables_dir.mkdir(parents=True, exist_ok=True)
    mapping = {
        "runs_measured.csv": results.measured_runs,
        "runs_warmup.csv": results.warmup_runs,
        "run_stats_all.csv": results.run_stats_all,
        "run_stats_success_only.csv": results.run_stats_success_only,
        "per_run_provisioning.csv": results.per_run_provisioning,
        "two_stage_provisioning.csv": results.two_stage_provisioning,
        "pooled_provisioning.csv": results.pooled_provisioning,
        "failure_breakdown.csv": results.failure_breakdown,
        "per_run_pg.csv": results.per_run_pg,
        "pg_config_stats.csv": results.pg_config_stats,
        "wait_event_stats.csv": results.wait_event_stats,
        "reliability_stats.csv": results.reliability_stats,
    }
    saved: list[Path] = []
    for name, df in mapping.items():
        p = tables_dir / name
        df.to_csv(p, index=False)
        saved.append(p)
    return saved


def generate_report(
    data: ExperimentData,
    results: AnalysisResults,
    out_dir: Path,
    chart_paths: list[Path],
) -> Path:
    """Generate report.md summarizing statistics, methodology, caveats, and charts."""
    manifest = data.experiment_manifest
    exp_id = manifest.get("experiment_id", "unknown")
    pre = manifest.get("preflight") or {}
    ctrl = manifest.get("controlled") or {}

    n_total = len(data.runs_df)
    n_warmup = len(results.warmup_runs)
    n_measured = len(results.measured_runs)
    n_missing = int(data.runs_df["has_missing_artifacts"].sum())
    n_col_err = int(data.runs_df["has_collector_errors"].sum())

    # Compact display views for report tables
    run_cols = [
        "config_label",
        "n_runs",
        "n_success",
        "n_failed",
        "failure_rate",
        "wall_mean_ms",
        "wall_median_ms",
        "wall_std_ms",
        "wall_min_ms",
        "wall_p90_ms",
        "wall_p95_ms",
        "wall_max_ms",
        "wall_cv_pct",
    ]
    run_tbl = results.run_stats_all[run_cols].copy() if not results.run_stats_all.empty else pd.DataFrame()
    if not run_tbl.empty:
        run_tbl["failure_rate"] = run_tbl["failure_rate"] * 100.0
        run_tbl = run_tbl.rename(columns={"failure_rate": "fail_pct"})

    two_stage_tbl = results.two_stage_provisioning[
        [
            "config_label",
            "n_runs",
            "median_of_run_medians_ms",
            "between_run_median_std_ms",
            "median_of_run_p95_ms",
            "between_run_p95_std_ms",
            "max_of_run_max_ms",
        ]
    ] if not results.two_stage_provisioning.empty else pd.DataFrame()

    pooled_tot = results.pooled_provisioning[
        results.pooled_provisioning["phase_metric"] == "total_provision_ms"
    ][
        [
            "config_label",
            "n_obs",
            "n_ok",
            "n_fail",
            "mean_ms",
            "median_ms",
            "p90_ms",
            "p95_ms",
            "p99_ms",
            "max_ms",
        ]
    ] if not results.pooled_provisioning.empty else pd.DataFrame()

    pg_tbl = results.pg_config_stats[
        [
            "config_label",
            "total_checkpoints",
            "mean_checkpoints_per_run",
            "cp_duration_median_ms",
            "cp_duration_max_ms",
            "cp_sync_median_ms",
            "cp_sync_max_ms",
            "cp_total_sync_mean_per_run_ms",
            "peak_total_conns_max",
            "peak_active_backends_max",
            "peak_clones_active_max",
            "peak_drops_active_max",
            "peak_container_mem_median_mib",
        ]
    ] if not results.pg_config_stats.empty else pd.DataFrame()

    rel_tbl = results.reliability_stats.copy()
    if not rel_tbl.empty:
        for col in [
            "run_fail_rate",
            "run_fail_ci_low",
            "run_fail_ci_high",
            "provisioning_fail_rate",
            "pool_timeout_rate",
            "teardown_fail_rate",
        ]:
            rel_tbl[col] = rel_tbl[col] * 100.0
        rel_tbl = rel_tbl[
            [
                "config_label",
                "n_runs",
                "run_fail_count",
                "run_fail_rate",
                "run_fail_ci_low",
                "run_fail_ci_high",
                "provisioning_total",
                "provisioning_fail_count",
                "pool_timeout_count",
                "teardown_fail_count",
                "teardown_fail_rate",
            ]
        ]

    top_client_waits = (
        results.wait_event_stats[results.wait_event_stats["backend_class"] == "client"]
        .groupby("config_label")
        .head(5)
        [["config_label", "state", "wait_event_type", "wait_event", "sample_backend_count", "pct_within_class"]]
        if not results.wait_event_stats.empty
        else pd.DataFrame()
    )

    svg_charts = sorted(p for p in chart_paths if p.suffix.lower() == ".svg")
    chart_md = "\n".join(
        f"### {p.stem.replace('_', ' ').title()}\n\n![{p.stem}](charts/{p.name})\n"
        for p in svg_charts
    )

    report_text = f"""# Experiment Analysis Report: `{exp_id}`

## 1. Experiment Provenance & Data Integrity

- **Description**: {manifest.get('description', 'N/A')}
- **Created At**: `{manifest.get('created_at', 'N/A')}`
- **Git Commit / Tag**: `{pre.get('git_commit', 'N/A')}` (`{pre.get('git_tag', 'N/A')}`, dirty={pre.get('git_dirty', 'N/A')})
- **Host**: `{pre.get('cpu_model', 'N/A')}` ({pre.get('physical_cores', '?')}C/{pre.get('logical_cpus', '?')}T, {float(pre.get('total_ram_bytes', 0)) / (1024**3):.1f} GiB RAM, kernel `{pre.get('kernel_version', 'N/A')}`)
- **Runtime**: `{pre.get('container_runtime', 'N/A')}` ({pre.get('container_runtime_version', 'N/A')}), storage driver `{pre.get('podman_storage_driver', 'N/A')}`, backing FS `{pre.get('backing_filesystem', 'N/A')}`
- **Controlled Parameters**: `postgres_image={ctrl.get('postgres_image')}`, `max_connections={ctrl.get('max_connections')}`, `pool_max_conns={ctrl.get('pool_max_conns')}`, `setup_timeout_s={ctrl.get('setup_timeout_s')}`, `ping_timeout_s={ctrl.get('ping_timeout_s')}`, `teardown_timeout_s={ctrl.get('teardown_timeout_s')}`
- **Run Counts**: **{n_total} total** ({n_warmup} warmup runs separated, **{n_measured} measured runs** analyzed)
- **Integrity Checks**: checksum failures={len(data.checksum_failures)}, runs with missing artifacts={n_missing}, runs with collector errors={n_col_err}

---

## 2. Run-Level Statistics (Measured Runs)

{_df_to_markdown(run_tbl)}

> **Note**: Full preserved per-run records are in `tables/runs_measured.csv` and `tables/runs_warmup.csv`. Success-only stats (showing survivorship bias when failed runs are excluded) are in `tables/run_stats_success_only.csv`.

---

## 3. Provisioning & Teardown Statistics

### 3.1 Two-Stage (Run-First) Summary
Aggregates each run's within-run median/p95/max first, then summarizes across runs so within-run observations are not conflated with independent repetitions.

{_df_to_markdown(two_stage_tbl)}

### 3.2 Pooled `total_provision_ms` Distribution (Clustered Within Runs)

{_df_to_markdown(pooled_tot)}

### 3.3 Failure Breakdown by Phase & Error Category

{_df_to_markdown(results.failure_breakdown)}

> Full phase-specific distributions (`clone_connect_ms`, `clone_exec_ms`, `pool_create_ping_ms`, `teardown_ms`) with cluster-bootstrap 95% CIs are in `tables/pooled_provisioning.csv`.

---

## 4. PostgreSQL & Resource Statistics

{_df_to_markdown(pg_tbl)}

### 4.1 Top Client Wait Events (`pg_stat_activity`, excluding idle background workers)

{_df_to_markdown(top_client_waits)}

---

## 5. Reliability Statistics (with Wilson 95% CIs)

{_df_to_markdown(rel_tbl)}

---

## 6. Statistical Methodology & Interpretation Caveats

1. **Why percentiles matter & why averages alone are insufficient**: Provisioning and checkpoint latencies are strongly right-skewed and multimodal (fast path vs. fsync/checkpoint stalls vs. timeout tails). Means are pulled upward by a few extreme events while hiding whether typical tests are fast or degraded. Reporting `p50`, `p90`, `p95`, `p99`, `min`, `max`, and `IQR`/`SD` exposes both typical behavior and tail risk.
2. **Why individual test observations within a run are not independent machine-level repetitions**: All ~147 tests inside a single run share the same PostgreSQL container, buffer cache, WAL, checkpointer, and disk/tmpfs state. Treating `N ≈ 1,470` test events as independent samples artificially shrinks confidence intervals. We therefore report **two-stage run-first summaries** and **cluster-bootstrap 95% CIs** (resampling whole `run_id`s) alongside pooled distributions.
3. **Separate reporting of run-level and within-run distributions**: Run-level tables (`n` repetitions per config) capture machine/OS/scheduler variability across runs; within-run tables (`per_run_provisioning.csv`) capture contention inside a single container lifecycle.
4. **Effect of failed, incomplete, and timeout-censored runs**: Failed runs (`exit_code != 0`) and timeout events (`pool_timeout` at `5s`, `setup_timeout` at `15s`, `teardown_timeout` at `5s`) are **never silently dropped**. Dropping failed runs introduces survivorship bias (making slow/failing configurations look faster than they are); right-censoring at timeout caps observed latencies at the configured deadline.
5. **Avoiding misleading claims from small samples**: With `n=10` measured runs per configuration in Stage A, run-level `p95`/`p99` is near or equal to the sample `max`, and binomial Wilson 95% CIs on `n=10` are wide. All individual run points are preserved and plotted directly.
6. **Outlier policy**: No outliers are silently removed. Warmup runs are separated explicitly into `runs_warmup.csv` rather than deleted.

---

## 7. Visualizations (SVG)

{chart_md}
"""

    report_path = out_dir / "report.md"
    report_path.write_text(report_text, encoding="utf-8")
    return report_path
