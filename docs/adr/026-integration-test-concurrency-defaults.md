# ADR 026: Integration Test Concurrency Defaults

- **Status:** Accepted
- **Date:** 2026-12-19

## Context

Ticket Forge uses a single PostgreSQL container with isolated ephemeral databases for integration tests.

Integration tests use Go's package-level concurrency (`-p`) and test-level concurrency (`-parallel`). Both affect the amount of concurrent database provisioning, test execution, and teardown activity.

Increasing concurrency can improve test throughput, but excessive concurrency can also increase PostgreSQL and storage contention, provisioning latency, and timeout failures.

We conducted two experiments under `experiments/integration-test-storage/` to evaluate storage modes and concurrency configurations.

## Decision

Use the following default concurrency settings:

- Package parallelism (`-p`): **4**
- Test parallelism (`-parallel`): **4**

These defaults apply to both tmpfs-backed and storage-backed integration tests.

The values are intentionally kept consistent across storage modes to provide a simple and predictable developer experience.

## Rationale

The experiments showed that:

- tmpfs-backed testing was substantially faster and more reliable than container disk storage on the tested Fedora/Podman environment.
- `-p 4 -parallel 4` provided a good balance between overall test runtime, provisioning latency, reliability, and resource consumption.
- Increasing test parallelism from 4 to 8 provided negligible additional throughput in the tested tmpfs configuration while increasing provisioning latency and memory consumption.
- Storage-backed testing experienced significant provisioning and teardown degradation at higher concurrency. In particular, `-p 4 -parallel 4` produced failed runs in both experiment stages.

Although `-p 2 -parallel 4` was more reliable for storage-backed testing, a common default was chosen for simplicity. Storage-backed users can override concurrency when necessary.

## Override

The defaults can be overridden through the Makefile:

```bash
make test P=2 PARALLEL=4
```

Or by invoking the test runner directly:

```bash
go run ./cmd/test -p 2 -parallel 4 ./...
```

## Consequences

- Developers get consistent defaults without needing to specify concurrency flags.
- The test runner remains configurable for machines with different resource limits or storage characteristics.
- Storage-backed testing may be slower and less reliable at the common default concurrency.
- The chosen values are experimentally supported for the tested environment, not guaranteed to be optimal on every CI runner or developer machine.

## References

- `experiments/integration-test-storage/README.md`
- Stage A: `stage-a-storage-screening`
- Stage B: `stage-b-concurrency-scaling`
- ADR 024: Ephemeral Per-Test Databases via Template Cloning
- ADR 025: Single-Container Go Test Runner
