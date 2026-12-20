# ADR 026: Integration Test Defaults

- **Status:** Accepted
- **Date:** 2026-12-19
- **Updated:** 2026-12-20

## Context

Ticket Forge uses a single PostgreSQL container with isolated ephemeral databases for integration tests.

Two runner configuration choices strongly affect test runtime, reliability, and host resource usage:

- Container storage mode, choosing between RAM-backed `tmpfs` and container disk storage for PostgreSQL data.
- Package-level and test-level concurrency, which control the amount of concurrent database provisioning, test execution, and teardown activity.

Excessive disk I/O or concurrency can increase PostgreSQL and storage contention, provisioning latency, and timeout failures.

We conducted two experiments under `experiments/integration-test-storage/` to evaluate storage modes and concurrency configurations.

## Decision

Use the following default integration test settings:

- Storage mode: **RAM-backed `tmpfs`**
- Package parallelism: **4**
- Test parallelism: **4**

The concurrency defaults apply to both `tmpfs` and container disk storage modes. Container disk storage remains supported as an explicit opt-in override for environments with tighter memory limits.

The concurrency values are intentionally kept consistent across storage modes to provide a simple and predictable developer experience.

## Rationale

The experiments showed that:

- `tmpfs`-backed testing was substantially faster and more reliable than container disk storage on the tested Fedora/Podman environment.
- Package parallelism of 4 with test parallelism of 4 provided a good balance between overall test runtime, provisioning latency, reliability, and resource consumption.
- Increasing test parallelism from 4 to 8 provided negligible additional throughput in the tested `tmpfs` configuration while increasing provisioning latency and memory consumption.
- Container disk storage experienced significant provisioning and teardown degradation at higher concurrency, including failed runs at the chosen default concurrency in both experiment stages.

Defaulting to `tmpfs` gives developers fast and reliable runs out of the box, while keeping concurrency defaults common across both modes preserves simplicity. Users who opt into disk-backed storage can lower concurrency when necessary.

## Consequences

- Developers get fast, reliable, and consistent defaults out of the box without extra configuration.
- `tmpfs` consumes host memory proportional to the concurrent database workload.
- The test runner remains configurable for machines with different memory limits or storage characteristics.
- Opting into container disk storage may be slower and less reliable at the common default concurrency.
- The chosen values are experimentally supported for the tested environment, not guaranteed to be optimal on every CI runner or developer machine.

## References

- `experiments/integration-test-storage/README.md`
- Stage A: `stage-a-storage-screening`
- Stage B: `stage-b-concurrency-scaling`
- ADR 024: Ephemeral Per-Test Databases via Template Cloning
- ADR 025: Single-Container Go Test Runner
