# Integration Test Storage & Concurrency Experiment Framework

Reproducible Go-based orchestrator and telemetry collector for investigating PostgreSQL storage backing (`storage` vs `tmpfs`) and test concurrency (`-p` and `-parallel`) in Ticket Forge.

## Fedora / Podman Environment

Ensure the user Podman socket is running (`systemctl --user start podman.socket`) and export:

```bash
export TESTCONTAINERS_PROVIDER=podman
export DOCKER_HOST=unix:///run/user/$(id -u)/podman/podman.sock
export TESTCONTAINERS_RYUK_DISABLED=true
```

## Go Orchestrator (`cmd/experiment`)

List configured experiment matrices (`config/configurations.json`):
```bash
go run ./experiments/integration-test-storage/cmd/experiment list
```

Run environment preflight check (verifies Go, Podman socket, `postgres:18` image, CPU/RAM):
```bash
go run ./experiments/integration-test-storage/cmd/experiment validate --preflight-only
```

Dry-run a named matrix (prints resolved schedule & preflight without executing tests):
```bash
go run ./experiments/integration-test-storage/cmd/experiment run --config stage-a-storage-screening --dry-run
```

Execute a named experiment matrix (writes raw artifacts to `results/raw/<experiment-id>/`, see `config/schema.md`):
```bash
go run ./experiments/integration-test-storage/cmd/experiment run --config stage-a-storage-screening
go run ./experiments/integration-test-storage/cmd/experiment run --config stage-b-concurrency-scaling
```

Run an ad-hoc comparison (`--order` supports `sequential`, `alternate`, `random`; `--warmup` adds discarded warmup runs):
```bash
go run ./experiments/integration-test-storage/cmd/experiment run \
  --storage tmpfs \
  --package-parallel 2 \
  --test-parallel 4 \
  --repetitions 3 \
  --warmup 1 \
  --order alternate \
  --seed 42
```

Validate collected raw artifacts and SHA-256 checksums (for an experiment or a single `--run-dir`):
```bash
go run ./experiments/integration-test-storage/cmd/experiment validate --experiment-dir experiments/integration-test-storage/results/raw/stage-a-storage-screening
```

Run Go unit tests for the experiment framework:
```bash
go test ./experiments/integration-test-storage/...
```

## Statistical Analysis & Visualization (`analysis/`)

Pure-Python pipeline (`uv`, `pandas`, `numpy`, `scipy`, `matplotlib`) that generates CSV tables, publication-quality SVG/PNG charts, and `report.md` directly from preserved raw artifacts.

### Why

- **No averages-only reporting**: Provisioning and checkpoint latencies are right-skewed and timeout-censored (`5s` ping/teardown, `15s` setup). Reports `p50`, `p90`, `p95`, `p99`, `min`, `max`, `IQR`, `SD`, and `CV%`.
- **Clustered within-run observations**: Tests within a run share one PostgreSQL container, buffer cache, WAL, and checkpointer. Reports **two-stage (run-first) summaries** and **cluster-bootstrap 95% CIs** alongside pooled distributions.
- **No silent drops**: Warmup runs are separated (`runs_warmup.csv`); failed runs (`exit_code != 0`) and timeouts are retained (`run_stats_success_only.csv` is exported separately to expose survivorship bias).
- **Small-sample honesty**: Failure rates use **Wilson 95% CIs**, and individual runs are plotted alongside summary boxes.

### Outputs (`results/analysis/<experiment-id>/`)

- `report.md`: Provenance, integrity summary, statistical tables, methodology caveats, and embedded SVG charts.
- `tables/*.csv`: Preserved per-run records (`runs_measured.csv`, `runs_warmup.csv`), run-level stats (`run_stats_all.csv`, `run_stats_success_only.csv`), provisioning stats (`per_run_provisioning.csv`, `two_stage_provisioning.csv`, `pooled_provisioning.csv`, `failure_breakdown.csv`), PostgreSQL metrics (`per_run_pg.csv`, `pg_config_stats.csv`, `wait_event_stats.csv`), and `reliability_stats.csv`.
- `charts/*.svg` (and `.png`): ECDF provisioning latency, run wall-clock repetitions, pass/warning/fail outcomes, provisioning phase breakdown, checkpoint duration, checkpoint sync duration, client wait-event distribution, latency vs. concurrency, peak container memory vs. storage mode, and failure rates vs. concurrency.

### Usage

Install Python dependencies:
```bash
uv --directory experiments/integration-test-storage/analysis sync --extra dev
```

Run analysis on Stage A (or Stage B by changing `--experiment-dir` and `--out-dir`):
```bash
uv --directory experiments/integration-test-storage/analysis run tf-analysis \
  --experiment-dir ../results/raw/stage-a-storage-screening \
  --out-dir ../results/analysis/stage-a-storage-screening \
  --formats svg png \
  --verify-checksums
```

Run analysis unit tests:
```bash
uv --directory experiments/integration-test-storage/analysis run pytest -v
```
