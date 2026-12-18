# Raw Artifacts & Configuration Schema (v1.0)

## `configurations.json`
- `controlled`: Fixed parameters (`postgres_image`, `max_connections`, `pool_max_conns`, `pool_min_conns`, `setup_timeout_s`, `ping_timeout_s`, `teardown_timeout_s`, `test_packages`).
- `matrix`: `storage_modes` (`"storage" | "tmpfs"`), `package_parallel`, `test_parallel`, `warmup_runs`, `repetitions`, `order` (`"sequential" | "alternate" | "random"`), `seed` (`0` = time-based), `cooldown_seconds`.

## Per-Run Raw Directory (`results/raw/<experiment-id>/<run-id>/`)
- `manifest.json`: Run-level provenance, host/runtime metadata, phase timings, provisioning counts, `collector_errors`, `missing_artifacts`. Nullable fields use `null` when unmeasured.
- `config.json`: Effective run configuration and `RunSpec`.
- `runner-phases.json`: Container ID, digest, container start, template creation, Goose migration, `go test` timings, and `pg_stat_checkpointer` before/after snapshots.
- `provisioning/<pid>.jsonl`: Per-process `provision` and `teardown` events from `internal/testdb` (schema `1.0`).
- `activity.jsonl`: 250ms `pg_stat_activity` samples (all intervals preserved).
- `checkpoints.jsonl`: Parsed PostgreSQL `checkpoint starting` / `checkpoint complete` events from `postgres.log`.
- `resource-metrics.jsonl`: 1s host memory/swap and container CPU/memory snapshots.
- `postgres.log`: Full container logs (captured even on failure/cancellation).
- `container-inspect.json`: Container inspect JSON with `Env` secrets redacted.
- `stdout.log`, `stderr.log`, `run.log`: Subprocess and orchestrator logs.
- `checksums.txt`: SHA-256 digests of all raw files in the run directory.
