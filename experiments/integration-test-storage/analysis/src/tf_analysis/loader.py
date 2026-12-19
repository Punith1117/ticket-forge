"""Raw artifact loader and SHA-256 integrity validator."""

from __future__ import annotations

import hashlib
import json
from dataclasses import dataclass
from pathlib import Path
from typing import Any

import pandas as pd


@dataclass
class ExperimentData:
    """Normalized raw data tables for an experiment."""

    experiment_manifest: dict[str, Any]
    runs_df: pd.DataFrame
    provisioning_df: pd.DataFrame
    checkpoints_df: pd.DataFrame
    activity_samples_df: pd.DataFrame
    wait_events_df: pd.DataFrame
    resources_df: pd.DataFrame
    checksum_failures: list[str]


def _read_jsonl(path: Path) -> list[dict[str, Any]]:
    """Read a JSONL file into a list of dicts, returning [] if missing."""
    if not path.exists():
        return []
    records: list[dict[str, Any]] = []
    with path.open("r", encoding="utf-8") as f:
        for line in f:
            line = line.strip()
            if line:
                records.append(json.loads(line))
    return records


def verify_run_checksums(run_dir: Path) -> list[str]:
    """Verify SHA-256 digests in checksums.txt for a run directory."""
    checksums_path = run_dir / "checksums.txt"
    if not checksums_path.exists():
        return [f"{run_dir.name}: missing checksums.txt"]

    failures: list[str] = []
    with checksums_path.open("r", encoding="utf-8") as f:
        for raw_line in f:
            line = raw_line.strip()
            if not line:
                continue
            parts = line.split(None, 1)
            if len(parts) != 2:
                failures.append(f"{run_dir.name}: malformed checksum line: {line}")
                continue
            expected_hash, rel_path = parts[0], parts[1].lstrip("*")
            target = run_dir / rel_path
            if not target.exists():
                failures.append(f"{run_dir.name}: missing file {rel_path}")
                continue
            digest = hashlib.sha256(target.read_bytes()).hexdigest()
            if digest != expected_hash:
                failures.append(f"{run_dir.name}: checksum mismatch for {rel_path}")
    return failures


def _extract_checkpointer_deltas(phases_path: Path) -> dict[str, Any]:
    """Extract pg_stat_checkpointer before/after deltas from runner-phases.json."""
    if not phases_path.exists():
        return {}
    phases = json.loads(phases_path.read_text(encoding="utf-8"))
    before = phases.get("checkpointer_before") or {}
    after = phases.get("checkpointer_after") or {}
    if not before or not after:
        return {}
    return {
        "cp_stat_num_timed": (after.get("num_timed", 0) or 0) - (before.get("num_timed", 0) or 0),
        "cp_stat_num_requested": (after.get("num_requested", 0) or 0) - (before.get("num_requested", 0) or 0),
        "cp_stat_num_done": (after.get("num_done", 0) or 0) - (before.get("num_done", 0) or 0),
        "cp_stat_write_ms": (after.get("write_time_ms", 0) or 0) - (before.get("write_time_ms", 0) or 0),
        "cp_stat_sync_ms": (after.get("sync_time_ms", 0) or 0) - (before.get("sync_time_ms", 0) or 0),
        "cp_stat_buffers_written": (after.get("buffers_written", 0) or 0) - (before.get("buffers_written", 0) or 0),
    }


def load_experiment(experiment_dir: Path, verify_checksums: bool = False) -> ExperimentData:
    """Load all raw artifacts from an experiment directory into DataFrames."""
    exp_manifest_path = experiment_dir / "experiment-manifest.json"
    if not exp_manifest_path.exists():
        raise FileNotFoundError(f"experiment-manifest.json not found in {experiment_dir}")

    exp_manifest = json.loads(exp_manifest_path.read_text(encoding="utf-8"))
    schedule_index = {
        (
            item["is_warmup"],
            item["storage_mode"],
            item["package_parallel"],
            item["test_parallel"],
        ): item["index"]
        for item in exp_manifest.get("schedule", [])
    }

    run_rows: list[dict[str, Any]] = []
    prov_rows: list[dict[str, Any]] = []
    cp_rows: list[dict[str, Any]] = []
    act_sample_rows: list[dict[str, Any]] = []
    wait_rows: list[dict[str, Any]] = []
    res_rows: list[dict[str, Any]] = []
    checksum_failures: list[str] = []

    run_dirs = sorted(
        p for p in experiment_dir.iterdir() if p.is_dir() and (p / "manifest.json").exists()
    )
    if not run_dirs:
        raise FileNotFoundError(f"No run directories with manifest.json found in {experiment_dir}")

    for rep_idx, run_dir in enumerate(run_dirs, start=1):
        if verify_checksums:
            checksum_failures.extend(verify_run_checksums(run_dir))

        manifest = json.loads((run_dir / "manifest.json").read_text(encoding="utf-8"))
        run_id = manifest["run_id"]
        storage_mode = manifest["storage_mode"]
        pkg_par = int(manifest["package_parallel"])
        test_par = int(manifest["test_parallel"])
        is_warmup = bool(manifest.get("is_warmup", False))
        concurrency = pkg_par * test_par
        config_label = f"{storage_mode} p={pkg_par} par={test_par}"

        # Resolve schedule index from config.json if available
        cfg_path = run_dir / "config.json"
        sched_idx = rep_idx
        if cfg_path.exists():
            cfg = json.loads(cfg_path.read_text(encoding="utf-8"))
            spec_idx = (cfg.get("spec") or {}).get("index")
            if spec_idx is not None:
                sched_idx = int(spec_idx)
        else:
            key = (is_warmup, storage_mode, pkg_par, test_par)
            sched_idx = schedule_index.get(key, rep_idx)

        cp_deltas = _extract_checkpointer_deltas(run_dir / "runner-phases.json")

        run_row = {
            "run_id": run_id,
            "schedule_index": sched_idx,
            "is_warmup": is_warmup,
            "storage_mode": storage_mode,
            "package_parallel": pkg_par,
            "test_parallel": test_par,
            "concurrency": concurrency,
            "config_label": config_label,
            "started_at": manifest.get("started_at"),
            "ended_at": manifest.get("ended_at"),
            "wall_clock_ms": manifest.get("wall_clock_ms"),
            "container_start_ms": manifest.get("container_start_ms"),
            "template_create_ms": manifest.get("template_create_ms"),
            "migration_ms": manifest.get("migration_ms"),
            "go_test_ms": manifest.get("go_test_ms"),
            "exit_code": manifest.get("exit_code"),
            "cancelled": bool(manifest.get("cancelled", False)),
            "provisioning_total": manifest.get("provisioning_total", 0) or 0,
            "provisioning_ok": manifest.get("provisioning_ok", 0) or 0,
            "provisioning_fail": manifest.get("provisioning_fail", 0) or 0,
            "pool_ping_fail": manifest.get("pool_ping_fail", 0) or 0,
            "teardown_fail": manifest.get("teardown_fail", 0) or 0,
            "peak_container_mem_bytes": manifest.get("peak_container_mem_bytes"),
            "avail_ram_before_bytes": manifest.get("avail_ram_before_bytes"),
            "total_ram_bytes": manifest.get("total_ram_bytes"),
            "missing_artifacts": json.dumps(manifest.get("missing_artifacts") or []),
            "collector_errors": json.dumps(manifest.get("collector_errors") or []),
            "has_missing_artifacts": bool(manifest.get("missing_artifacts")),
            "has_collector_errors": bool(manifest.get("collector_errors")),
            **cp_deltas,
        }
        run_rows.append(run_row)

        common_meta = {
            "run_id": run_id,
            "is_warmup": is_warmup,
            "storage_mode": storage_mode,
            "package_parallel": pkg_par,
            "test_parallel": test_par,
            "concurrency": concurrency,
            "config_label": config_label,
            "run_exit_code": manifest.get("exit_code"),
        }

        # Provisioning & teardown events
        prov_dir = run_dir / "provisioning"
        if prov_dir.exists():
            for pfile in sorted(prov_dir.glob("*.jsonl")):
                for ev in _read_jsonl(pfile):
                    prov_rows.append({**common_meta, **ev})

        # Checkpoints
        for cp in _read_jsonl(run_dir / "checkpoints.jsonl"):
            cp_rows.append({**common_meta, **cp})

        # Activity samples & wait events
        for act in _read_jsonl(run_dir / "activity.jsonl"):
            wait_groups = act.get("wait_groups") or []
            act_sample_rows.append(
                {
                    **common_meta,
                    "timestamp": act.get("timestamp"),
                    "elapsed_ms": act.get("elapsed_ms"),
                    "total_conns": act.get("total_conns", 0),
                    "active": act.get("active", 0),
                    "idle": act.get("idle", 0),
                    "starting": act.get("starting", 0),
                    "waiting": act.get("waiting", 0),
                    "clones_active": act.get("clones_active", 0),
                    "drops_active": act.get("drops_active", 0),
                }
            )
            for wg in wait_groups:
                wait_rows.append(
                    {
                        **common_meta,
                        "elapsed_ms": act.get("elapsed_ms"),
                        "state": wg.get("state") or "unknown",
                        "wait_event_type": wg.get("wait_event_type") or "None",
                        "wait_event": wg.get("wait_event") or "CPU/Running",
                        "count": int(wg.get("count", 0)),
                    }
                )

        # Resource metrics
        for res in _read_jsonl(run_dir / "resource-metrics.jsonl"):
            res_rows.append({**common_meta, **res})

    runs_df = pd.DataFrame(run_rows).sort_values("schedule_index").reset_index(drop=True)
    # Add per-config repetition index (1..k) for plotting across repetitions
    runs_df["rep_in_config"] = (
        runs_df.groupby(["is_warmup", "config_label"]).cumcount() + 1
    )

    return ExperimentData(
        experiment_manifest=exp_manifest,
        runs_df=runs_df,
        provisioning_df=pd.DataFrame(prov_rows),
        checkpoints_df=pd.DataFrame(cp_rows),
        activity_samples_df=pd.DataFrame(act_sample_rows),
        wait_events_df=pd.DataFrame(wait_rows),
        resources_df=pd.DataFrame(res_rows),
        checksum_failures=checksum_failures,
    )
