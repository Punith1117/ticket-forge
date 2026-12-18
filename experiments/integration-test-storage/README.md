# Integration Test Storage & Concurrency Experiment Framework

Reproducible Go-based orchestrator and telemetry collector for investigating PostgreSQL storage backing (`storage` vs `tmpfs`) and test concurrency (`-p` and `-parallel`) in Ticket Forge.

## Fedora / Podman Environment

```bash
export TESTCONTAINERS_PROVIDER=podman
export DOCKER_HOST=unix:///run/user/$(id -u)/podman/podman.sock
export TESTCONTAINERS_RYUK_DISABLED=true
```

## Usage

List configured experiment matrices:
```bash
go run ./experiments/integration-test-storage/cmd/experiment list
```

Run environment preflight check:
```bash
go run ./experiments/integration-test-storage/cmd/experiment validate --preflight-only
```

Dry-run a named matrix (prints resolved schedule & preflight without executing tests):
```bash
go run ./experiments/integration-test-storage/cmd/experiment run --config stage-a-storage-screening --dry-run
```

Run an ad-hoc comparison:
```bash
go run ./experiments/integration-test-storage/cmd/experiment run \
  --storage tmpfs \
  --package-parallel 2 \
  --test-parallel 4 \
  --repetitions 3
```

Validate collected raw artifacts and SHA-256 checksums:
```bash
go run ./experiments/integration-test-storage/cmd/experiment validate --experiment-dir experiments/integration-test-storage/results/raw/stage-a-storage-screening
```
