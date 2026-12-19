"""Unit tests for statistical analysis helpers."""

import numpy as np
import pandas as pd
import pytest

from tf_analysis.stats import (
    cluster_bootstrap_ci,
    compute_failure_breakdown,
    compute_per_run_provisioning,
    compute_run_stats,
    compute_two_stage_provisioning,
    wilson_ci,
)


def test_wilson_ci_bounds():
    rate, lo, hi = wilson_ci(3, 10)
    assert rate == pytest.approx(0.3)
    assert 0.0 < lo < rate < hi < 1.0

    rate0, lo0, hi0 = wilson_ci(0, 10)
    assert rate0 == 0.0
    assert lo0 == 0.0
    assert hi0 > 0.0


def test_cluster_bootstrap_ci_orders():
    df = pd.DataFrame(
        {
            "run_id": ["r1"] * 5 + ["r2"] * 5 + ["r3"] * 5,
            "val": [10, 12, 11, 13, 14, 20, 22, 21, 23, 24, 30, 32, 31, 33, 34],
        }
    )
    lo, hi = cluster_bootstrap_ci(df, "run_id", "val", np.median, n_boot=200, seed=1)
    assert 10.0 <= lo <= 22.0 <= hi <= 34.0


def test_run_stats_preserves_failed_runs():
    runs_df = pd.DataFrame(
        [
            {
                "run_id": "r1",
                "is_warmup": False,
                "storage_mode": "storage",
                "package_parallel": 4,
                "test_parallel": 4,
                "concurrency": 16,
                "config_label": "storage p=4 par=4",
                "wall_clock_ms": 40000.0,
                "go_test_ms": 35000.0,
                "exit_code": 0,
            },
            {
                "run_id": "r2",
                "is_warmup": False,
                "storage_mode": "storage",
                "package_parallel": 4,
                "test_parallel": 4,
                "concurrency": 16,
                "config_label": "storage p=4 par=4",
                "wall_clock_ms": 50000.0,
                "go_test_ms": 45000.0,
                "exit_code": 1,
            },
        ]
    )
    all_stats = compute_run_stats(runs_df, success_only=False)
    ok_stats = compute_run_stats(runs_df, success_only=True)

    assert all_stats.iloc[0]["n_runs"] == 2
    assert all_stats.iloc[0]["n_failed"] == 1
    assert all_stats.iloc[0]["failure_rate"] == pytest.approx(0.5)
    assert ok_stats.iloc[0]["n_runs"] == 1
    assert ok_stats.iloc[0]["wall_mean_ms"] == pytest.approx(40000.0)


def test_two_stage_and_failure_breakdown():
    prov_df = pd.DataFrame(
        [
            {
                "run_id": "r1",
                "is_warmup": False,
                "storage_mode": "storage",
                "package_parallel": 4,
                "test_parallel": 4,
                "concurrency": 16,
                "config_label": "storage p=4 par=4",
                "event_type": "provision",
                "total_provision_ms": 100.0,
                "teardown_ms": None,
                "success": True,
                "error_category": None,
                "error_message": None,
            },
            {
                "run_id": "r1",
                "is_warmup": False,
                "storage_mode": "storage",
                "package_parallel": 4,
                "test_parallel": 4,
                "concurrency": 16,
                "config_label": "storage p=4 par=4",
                "event_type": "provision",
                "total_provision_ms": 5000.0,
                "teardown_ms": None,
                "success": False,
                "error_category": "pool_timeout",
                "error_message": "context deadline exceeded",
            },
        ]
    )
    per_run = compute_per_run_provisioning(prov_df)
    assert per_run.iloc[0]["n_provision"] == 2
    assert per_run.iloc[0]["n_provision_fail"] == 1

    two_stage = compute_two_stage_provisioning(per_run)
    assert two_stage.iloc[0]["n_runs"] == 1

    fb = compute_failure_breakdown(prov_df)
    assert len(fb) == 1
    assert fb.iloc[0]["error_category"] == "pool_timeout"
    assert fb.iloc[0]["fail_count"] == 1
