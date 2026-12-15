# ADR-025: Single-Container Go Test Runner for Integration Tests

- **Status:** Accepted
- **Date:** 2026-12-16

## Context

TicketForge's integration tests require a running PostgreSQL instance. Previously, database setup was managed independently at the test-package level against a shared external database.

When executing the full test suite, Go compiles and runs each test package in a separate process and executes packages concurrently by default. If each package independently provisioned its own PostgreSQL container, a full suite run would start multiple redundant containers simultaneously. That approach increases startup latency, wastes memory and CPU, complicates lifecycle coordination, and risks race conditions during container creation and teardown.

We need a single, shared PostgreSQL instance for the duration of a test run while keeping individual tests isolated at the database level. Infrastructure orchestration and database isolation solve two separate problems: this ADR defines how the shared PostgreSQL container is orchestrated for a test invocation, while [ADR-024](024-ephemeral-per-test-databases-via-template-cloning.md) defines how each test obtains an isolated database within that instance.

## Decision

Introduce a dedicated, thin Go test runner that owns the PostgreSQL container lifecycle for each integration-test invocation and delegates test execution directly to the native Go test toolchain.

### One disposable container per test invocation

For each integration-test run, the runner starts exactly one temporary PostgreSQL container using Podman. The container exists solely for the duration of that test run and is destroyed afterward; no persistent testing container is retained between runs.

The container supports two PostgreSQL storage modes while preserving the same single-container, disposable lifecycle:

- **Default (storage-backed):** The PostgreSQL data directory uses standard container storage, avoiding extra host RAM pressure by default.
- **Optional (RAM-backed tmpfs):** Explicitly enabled via the runner's `--tmpfs` flag, mounting the PostgreSQL data directory in memory to reduce disk I/O when faster execution is desired and sufficient RAM is available.

In both modes, destroying the container after the test run removes the entire test environment with no leftover database state.

### Centralized infrastructure orchestration

The test runner is solely responsible for infrastructure orchestration across the test run:

1. Starting the temporary Podman PostgreSQL container.
2. Waiting until PostgreSQL is ready to accept connections.
3. Creating the global template database.
4. Applying all Goose migrations to the template database.
5. Closing all connections to the template database before tests start.
6. Exporting the PostgreSQL connection configuration to test processes via environment variables.
7. Launching the Go test command.
8. Terminating test processes and removing the container when execution completes.

Individual integration-test packages must not start, stop, or manage PostgreSQL containers.

### Intentionally thin wrapper over Go's test toolchain

The runner must remain a thin orchestration wrapper rather than becoming a custom test framework. Aside from its own infrastructure option (`--tmpfs`), all command-line arguments passed to the runner are forwarded verbatim to Go's test command, without selective Go flag parsing or reimplementation of Go's test runner behavior. Go remains solely responsible for test discovery, filtering, parallelism, race detection, verbosity, and reporting.

### Runner-owned environment configuration

The runner owns supplying PostgreSQL connection details to test processes through environment variables. Test packages consume this configuration without needing to know how the container was provisioned or how connection endpoints were assigned, keeping test code decoupled from infrastructure orchestration.

### Signal and process lifecycle management

Cleanup must not depend on successful test completion. When a run finishes normally or is interrupted—such as when the user presses Ctrl+C or the process receives `SIGINT` or `SIGTERM`—the runner must terminate the active test subprocesses and ensure the temporary Podman container is removed, preventing orphaned test processes and leftover containers.

### No build-tag behavior overrides

Integration tests must not use Go build tags to alter their database setup contract depending on whether they are invoked through the runner or directly via Go's test command. The contract remains uniform: the runner provisions the infrastructure and environment, and the test packages consume that environment consistently.

## Alternatives Considered

### Package-level Testcontainers management

Rejected.

Managing containers inside individual test packages—for example, via per-package Testcontainers hooks—causes Go's multi-process package execution to spawn multiple independent containers during a full suite run. Centralizing container management in a dedicated runner guarantees that exactly one container is created per test invocation without sacrificing parallel package execution.

## Consequences

### Positive

- Exactly one PostgreSQL container is created per integration-test invocation, eliminating redundant container startup across packages.
- Infrastructure lifecycle management is centralized in one place.
- Native Go test behavior, flags, and parallel package execution remain fully intact.
- Consistent environment configuration is provided across all test packages.
- Safe default storage-backed execution with opt-in `--tmpfs` memory-backed acceleration, without leaving persistent test data or orphaned container state in either mode.
- Test packages stay cleanly separated from container orchestration details.

### Negative

- Running integration tests requires launching them through the runner (or supplying an equivalent pre-migrated environment) so the container and template database are provisioned.
- The runner adds an orchestration component that must be maintained alongside the test suite.
- The runner must reliably handle subprocess coordination, OS signals, and cleanup across failure modes.
- Default storage-backed runs incur container disk I/O, while opting into `--tmpfs` consumes host memory proportional to the concurrent database workload.

## Revisit When

- Default storage-backed container I/O becomes a consistent bottleneck and RAM-backed tmpfs should become the default.
- Memory consumption under `--tmpfs` becomes a bottleneck or test databases outgrow practical memory limits.
- Container startup or template migration becomes a significant bottleneck for test-suite execution time.
- The project adopts an alternative orchestration mechanism that provides equivalent single-instance lifecycle guarantees and isolation.
