"""Smoke tests for loader, chart generation, and report generation."""

import json
from pathlib import Path

from tf_analysis.charts import generate_all_charts
from tf_analysis.loader import load_experiment
from tf_analysis.report import export_tables, generate_report
from tf_analysis.stats import analyze_experiment


def _write_json(path: Path, obj: dict) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(obj), encoding="utf-8")


def _write_jsonl(path: Path, rows: list[dict]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text("\n".join(json.dumps(r) for r in rows) + "\n", encoding="utf-8")


def test_end_to_end_synthetic_experiment(tmp_path: Path):
    exp_dir = tmp_path / "raw"
    _write_json(
        exp_dir / "experiment-manifest.json",
        {
            "experiment_id": "synthetic-test",
            "description": "Synthetic test",
            "controlled": {
                "postgres_image": "postgres:18",
                "max_connections": 200,
                "pool_max_conns": 25,
                "setup_timeout_s": 15,
                "ping_timeout_s": 5,
                "teardown_timeout_s": 5,
            },
            "schedule": [],
        },
    )

    for idx, (mode, exit_code) in enumerate([("storage", 0), ("storage", 1), ("tmpfs", 0)], start=1):
        run_id = f"run-{idx}"
        rdir = exp_dir / run_id
        _write_json(
            rdir / "manifest.json",
            {
                "run_id": run_id,
                "is_warmup": False,
                "storage_mode": mode,
                "package_parallel": 2,
                "test_parallel": 4,
                "wall_clock_ms": 20000.0 + idx * 1000.0,
                "go_test_ms": 15000.0 + idx * 1000.0,
                "exit_code": exit_code,
                "provisioning_total": 2,
                "provisioning_ok": 2 if exit_code == 0 else 1,
                "provisioning_fail": 0 if exit_code == 0 else 1,
                "pool_ping_fail": 0 if exit_code == 0 else 1,
                "teardown_fail": 0,
                "peak_container_mem_bytes": 150_000_000,
            },
        )
        _write_jsonl(
            rdir / "provisioning" / "100.jsonl",
            [
                {
                    "event_type": "provision",
                    "clone_connect_ms": 5.0,
                    "clone_exec_ms": 100.0,
                    "pool_create_ping_ms": 10.0,
                    "total_provision_ms": 115.0,
                    "success": True,
                },
                {
                    "event_type": "provision",
                    "clone_connect_ms": 5.0,
                    "clone_exec_ms": 200.0,
                    "pool_create_ping_ms": 5000.0 if exit_code else 12.0,
                    "total_provision_ms": 5205.0 if exit_code else 217.0,
                    "success": exit_code == 0,
                    "error_category": "pool_timeout" if exit_code else None,
                    "error_message": "ping timeout" if exit_code else None,
                },
                {
                    "event_type": "teardown",
                    "teardown_ms": 40.0,
                    "success": True,
                },
            ],
        )
        _write_jsonl(
            rdir / "checkpoints.jsonl",
            [{"total_ms": 120, "sync_ms": 80, "longest_sync_ms": 30, "buffers_written": 100}],
        )
        _write_jsonl(
            rdir / "activity.jsonl",
            [
                {
                    "elapsed_ms": 250,
                    "total_conns": 12,
                    "active": 4,
                    "idle": 2,
                    "waiting": 0,
                    "clones_active": 2,
                    "drops_active": 1,
                    "wait_groups": [
                        {"state": "active", "wait_event_type": "IO", "wait_event": "DataFileWrite", "count": 2},
                        {"state": "bg", "wait_event_type": "Activity", "wait_event": "CheckpointerMain", "count": 1},
                    ],
                }
            ],
        )
        _write_jsonl(
            rdir / "resource-metrics.jsonl",
            [{"elapsed_ms": 1000, "host_mem_avail_bytes": 8_000_000_000, "host_swap_used_bytes": 0, "container_mem_bytes": 150_000_000}],
        )

    data = load_experiment(exp_dir, verify_checksums=False)
    results = analyze_experiment(data)
    out_dir = tmp_path / "out"
    export_tables(results, out_dir / "tables")
    charts = generate_all_charts(data, results, out_dir / "charts", formats=("svg",))
    report = generate_report(data, results, out_dir, charts)

    assert len(charts) == 10
    for c in charts:
        assert c.exists()
        assert "<svg" in c.read_text(encoding="utf-8")
    assert report.exists()
    assert "Experiment Analysis Report" in report.read_text(encoding="utf-8")
