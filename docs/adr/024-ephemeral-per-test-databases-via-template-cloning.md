# ADR-024: Ephemeral Per-Test Databases via PostgreSQL Template Cloning

- **Status:** Accepted
- **Date:** 2026-12-16

## Context

TicketForge's integration tests verify real database behavior across multiple domain modules, including constraints, transactions, locking, and asynchronous outbox processing. Previously, all integration test packages shared a single PostgreSQL database.

By default, Go's test toolchain compiles and executes different test packages in parallel. Because each package's database setup helper connected to the same shared database and performed global cleanup by deleting rows across roughly sixteen application tables before running tests, concurrent packages interfered with each other's state.

Two concrete categories of PostgreSQL failures were observed under parallel execution:

- **Foreign key RESTRICT violations (SQLSTATE 23001):** One test package deleted rows from a parent table while another unrelated package concurrently inserted child rows referencing those records, causing the cleanup operation to fail on foreign key restrictions.
- **Deadlocks (SQLSTATE 40P01):** Global cleanup helpers deleted records in child-to-parent order while concurrent tests inserted and updated records in parent-to-child order, resulting in conflicting lock acquisition orders and PostgreSQL deadlock detection.

As an immediate workaround, integration tests were serialized using the `-p 1` flag. While this eliminated the cross-package conflicts, it was strictly a temporary workaround rather than a long-term solution: it sacrificed parallel package execution, slowed feedback loops, and masked the underlying architectural flaw. The root cause was not parallel test execution, but the absence of database isolation between tests.

Database isolation and container orchestration address two distinct concerns: this ADR defines how individual tests are isolated at the database level, whereas [ADR-025](025-single-container-go-test-runner.md) defines how the shared PostgreSQL instance is provisioned and managed for a test run.

## Decision

Adopt ephemeral, isolated PostgreSQL databases for integration tests by cloning a single migrated template database for each test, paired with reusable test-data builders and fixtures.

### One isolated database per test

Every integration test receives its own independent, disposable PostgreSQL database created by cloning a pre-migrated template database. Because each test owns its entire database, tests share no mutable state and can freely insert, update, and delete records without affecting other tests running concurrently. When a test finishes—whether it passes or fails—its database is automatically dropped.

### One global migrated template database

The test PostgreSQL instance maintains one global template database. Before integration tests begin, the test runner creates this template database and applies all Goose schema migrations to it. Individual tests clone this already-migrated baseline rather than running migrations independently.

This establishes a single authoritative schema baseline, guarantees consistent schemas across all tests, eliminates repeated migration overhead, and speeds up database provisioning. The template database itself must never be used as a mutable test database.

### Template cloning concurrency handling

PostgreSQL requires a source template database to have no active connections when it is cloned. In addition, concurrent cloning requests targeting the same template database can encounter transient concurrency conflicts, specifically SQLSTATE `55006` (object in use).

Closing application connections to the template database before tests begin is necessary, but it must not be assumed to eliminate all concurrent cloning conflicts. The database provisioning contract therefore accounts for both connection lifecycle discipline and retry handling for transient `55006` errors, preserving parallel test execution without failing spuriously under concurrency.

### Builders and fixtures for test data

Integration tests will use reusable test-data builders instead of repeating hardcoded entity values and ad-hoc database inserts. Builders will cover core domain entities—including users, organizers, venues, venue bookings, events, reservations, and payments—supplying sensible defaults while allowing each test to override only the attributes relevant to its scenario. Where reusable predefined entity relationships are helpful, fixtures may complement builders. This improves test readability, consistency, and maintainability.

## Alternatives Considered

### Transactional rollback per test

Rejected.

Wrapping each integration test in a database transaction and rolling it back on completion fails to exercise authentic application and database semantics, including real commits, connection-pool behavior, and operations spanning multiple connections or transactions. Forcing application operations to participate in an artificial outer test transaction would alter the execution semantics under test and obscure concurrency or transaction-boundary bugs.

### Shared-database global cleanup

Rejected.

Deleting records across all application tables in a shared database couples unrelated test packages together and makes parallel execution unsafe. With an ephemeral database per test, global cleanup is unnecessary because every test starts from a clean, migrated baseline and owns its own database lifecycle.

## Consequences

### Positive

- Genuine database isolation between tests, eliminating cross-package interference.
- Safe parallel execution across test packages without relying on the `-p 1` workaround.
- Elimination of foreign key RESTRICT violations and deadlocks caused by competing cleanup routines.
- Removal of brittle global cleanup across application tables.
- Consistent schema and migration state across every integration test.
- Clearer, more maintainable test arrangement via builders and fixtures.

### Negative

- Provisioning and dropping a database per test introduces per-test overhead compared to reusing a single database.
- Template cloning concurrency constraints require explicit connection management and retry logic.
- Test infrastructure must reliably manage database lifecycles and cleanup on both success and failure.
- Concurrent test execution requires sufficient compute and memory resources to host multiple active databases simultaneously.

## Revisit When

- Per-test database cloning becomes a measurable bottleneck for overall test-suite execution time.
- The application adopts stateful infrastructure beyond PostgreSQL that cannot be adequately isolated through cloned databases.
- An alternative isolation mechanism achieves equivalent transactional fidelity and parallel safety with substantially lower operational complexity.
