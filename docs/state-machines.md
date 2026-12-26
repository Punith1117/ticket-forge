# State Machines

**Status:** Accepted  
**Scope:** Authentication & System Lifecycles (Implemented) and Ticketing Pipeline (Planned)

---

## Authentication and Asynchronous Processing

### Registration Verification Challenge Lifecycle

*(Implemented)*

A registration verification challenge is created when a user initiates registration via `POST /api/v1/auth/register`.

```mermaid
stateDiagram-v2
    [*] --> Active: Challenge created (expires in 24h)

    Active --> Consumed: CompleteRegistration succeeds
    Active --> Expired: 24h expiration elapsed

    Consumed --> [*]
    Expired --> [*]
```

#### Challenge States

| State | Condition | Meaning |
| --- | --- | --- |
| `active` | `consumed_at IS NULL AND now() < expires_at` | Valid challenge. Can be completed with password and display name. |
| `consumed` | `consumed_at IS NOT NULL` | Terminal. Successfully used to create a `User` account. Cannot be reused. |
| `expired` | `consumed_at IS NULL AND now() >= expires_at` | Terminal. Passed 24-hour validity window. Rejected upon submission. |

#### Rules

- Challenge token hash is validated via constant-time comparison in SQL.
- Atomic verification and consumption in a single transaction (`UPDATE … SET consumed_at = now() WHERE token_hash = $1 AND consumed_at IS NULL AND expires_at > now()`) prevents race conditions and token reuse.

---

### Password Reset Token Lifecycle

*(Implemented)*

A password reset token is created when a user requests a password reset for an existing account.

```mermaid
stateDiagram-v2
    [*] --> Active: Token created (expires in 20m)

    Active --> Used: Password reset succeeds
    Active --> Expired: 20m expiration elapsed

    Used --> [*]
    Expired --> [*]
```

#### Rules

- Token expires after 20 minutes and is single-use.
- Successful reset updates the password, consumes the token, and revokes all active sessions atomically.
- Reset requests never disclose whether an account exists.

---

### Session Lifecycle

*(Implemented)*

A stateful session is created in PostgreSQL upon successful login via `POST /api/v1/auth/login`.

```mermaid
stateDiagram-v2
    [*] --> Active: Login succeeds

    Active --> Active: Request within 30m (sliding idle refresh)
    Active --> Revoked: User logs out (POST /auth/logout)
    Active --> IdleExpired: 30m of inactivity elapsed
    Active --> AbsoluteExpired: 7 days elapsed since login

    Revoked --> [*]
    IdleExpired --> [*]
    AbsoluteExpired --> [*]
```

#### Session States

| State | Condition | Meaning |
| --- | --- | --- |
| `active` | `revoked_at IS NULL AND now() < idle_expires_at AND now() < absolute_expires_at` | Valid session. Authenticated requests succeed and refresh idle expiration. |
| `revoked` | `revoked_at IS NOT NULL` | Terminal. Explicitly invalidated upon logout. Requests return 401. |
| `idle_expired` | `revoked_at IS NULL AND now() >= idle_expires_at` | Terminal. No activity within 30 minutes. Requests return 401. |
| `absolute_expired` | `revoked_at IS NULL AND now() >= absolute_expires_at` | Terminal. Maximum 7-day lifetime reached. Requests return 401. |

#### Rules

- Sliding idle expiration is refreshed atomically in PostgreSQL on each authenticated request:
  `idle_expires_at = LEAST(now() + interval '30 minutes', absolute_expires_at)`.
- Sliding refresh never extends `absolute_expires_at`.
- Revoked sessions are retained for auditability (`revoked_at timestamptz`).
- Invalidation returns a generic 401 Unauthorized without disclosing whether the session was revoked, idle-expired, or absolutely expired.

---

### Outbox Event Lifecycle

*(Implemented)*

Transactional outbox records are written atomically with business state changes and processed asynchronously by background workers.

```mermaid
stateDiagram-v2
    [*] --> Pending: Business transaction commits

    Pending --> Processing: Worker claims event lease
    Processing --> Published: Event delivered successfully
    Processing --> Pending: Transient failure (retry scheduled with backoff)
    Processing --> Failed: Max attempts exceeded (terminal failure)

    Published --> [*]
    Failed --> [*]
```

#### Outbox Event States

| State | Constraint | Meaning |
| --- | --- | --- |
| `pending` | `status = 'pending'` | Event ready to be claimed when `now() >= next_attempt_at`. |
| `processing` | `status = 'processing' AND claim_token IS NOT NULL` | Exclusively leased by a worker until `claim_expires_at`. |
| `published` | `status = 'published' AND published_at IS NOT NULL` | Terminal. Successfully sent via email provider (SMTP/Resend) or broker. |
| `failed` | `status = 'failed'` | Terminal. Reached maximum retry limit (5 attempts) or unrecoverable error. |

#### Rules

- Lease acquisition uses `FOR UPDATE SKIP LOCKED` to allow multiple concurrent worker instances without lock contention.
- If a worker crashes while processing, the lease expires (`claim_expires_at < now()`) and the event is safely reclaimed by another worker.
- Retry backoff uses exponential delays with full jitter: `base * 2^(attempt-1) + jitter`.

---

## Ticketing Pipeline

### Event Lifecycle

An event is created directly in the `active` state. It does not have Draft or Published states.

Completion is derived from the event's schedule and is not a persisted lifecycle state.

```mermaid
stateDiagram-v2
    [*] --> Active: Event created

    Active --> Cancelled: Organizer cancels

    Active --> [*]: Event ends (derived completion)
    Cancelled --> [*]
```

### Event States

| State | Meaning |
| --- | --- |
| `active` | Event exists and has not been cancelled. It may be bookable depending on its booking availability, venue booking window, and inventory. |
| `cancelled` | Organizer cancelled the event. This is a terminal state. |

An active event is considered completed when the current time reaches or passes its `ends_at` timestamp. Its persisted status remains `active`.

### Rules

- An event references exactly one existing platform-managed venue.
- An event belongs to exactly one organizer.
- An event must have a valid start and end time.
- An event is created directly as `active`.
- An active event may have zero or more ticket categories. Having no categories does not prevent event creation.
- An active event does not necessarily mean that reservations are currently accepted.
- A cancelled event cannot accept new reservations or confirmations.
- A completed event is excluded from public listings (while remaining readable via direct event detail and history endpoints).
- A completed event cannot accept new reservations, checkout sessions, or payment confirmations; late successful payments become ineligible and trigger an automatic refund.
- Organizers cannot create a new event on an already-ended venue booking, toggle booking availability, or cancel a completed event.
- A cancelled event cannot be reactivated. The organizer must create a new event instead.
- Event cancellation initiates refunds for confirmed bookings.
- Event cancellation does not wait for refund processing to finish.
- Event completion is derived from `ends_at`; no persisted `completed` state is required.

### Venue Booking Lifecycle

A venue booking owns the physical venue and scheduled time window. Each active event references one venue booking belonging to the same organizer.

```mermaid
stateDiagram-v2
    [*] --> Active: Venue booking created

    Active --> Cancelled: Booking cancelled
    Cancelled --> [*]
```

Rules:

- Active venue bookings at the same venue cannot have overlapping time intervals.
- A venue booking can be associated with at most one active event.
- Rescheduling is allowed only while no reservation or booking history exists for the event.

### Event Rescheduling

Rescheduling updates the underlying venue booking's schedule (and optionally its venue) for an active event.

```mermaid
stateDiagram-v2
    state "Active event" as Active
    state "Active event with updated schedule" as Rescheduled

    Active --> Rescheduled: Reschedule succeeds
```

Rules:

- Only active events can be rescheduled.
- An event can be rescheduled only if it has never had any reservation or booking associated with it.
- This includes expired and cancelled reservations, not just currently held reservations.
- Reservation records are retained; they are not physically deleted to make an event eligible for rescheduling.
- The destination venue must be active.
- The new schedule must satisfy the event scheduling constraints.
- The venue scheduling exclusion constraint is authoritative.
- Rescheduling must be coordinated transactionally with reservation creation so that a reservation cannot race with a schedule change.

## Booking Availability

Booking availability is separate from the event lifecycle.

It controls whether new reservations may be created for an event.

```mermaid
stateDiagram-v2
    [*] --> Open: Event created

    Open --> Paused: Organizer pauses bookings
    Paused --> Open: Organizer resumes bookings
```

### Booking Availability States

| State | Meaning |
| --- | --- |
| `open` | The organizer has not paused new reservations. Other booking conditions still apply. |
| `paused` | New reservations are temporarily blocked. |

### Effective Availability

The effective availability shown to customers is derived from multiple conditions. It is not a single persisted state.

The evaluation order is:

1. Event is `cancelled` → Cancelled
2. Booking availability is `paused` → Paused
3. Current time is at or after the venue booking `ends_at` → Ended
4. All relevant inventory is exhausted → Sold out
5. Otherwise → Available

### Rules

- Booking availability defaults to `open`.
- Pausing bookings prevents new reservations.
- Pausing bookings does not invalidate existing Held reservations.
- Existing Held reservations may still be confirmed before their original expiration, provided all other confirmation conditions remain satisfied.
- Pausing bookings does not extend reservation expiration.
- Reservation expiration continues normally while bookings are paused.
- Event cancellation overrides booking availability and blocks all new reservations and confirmations.
- Event completion blocks all new reservations, checkout sessions, payment confirmations, and booking availability updates.

## Reservation Lifecycle

```mermaid
stateDiagram-v2
    [*] --> Held: Reservation created

    Held --> Confirmed: Payment succeeds
    Held --> Expired: Expiration reached
    Held --> Cancelled: Customer cancels
    Held --> Cancelled: Event cancelled

    Confirmed --> [*]
    Expired --> [*]
    Cancelled --> [*]
```

### Reservation States

| State | Meaning |
| --- | --- |
| `held` | Inventory is temporarily reserved for the customer. |
| `confirmed` | Reservation confirmation succeeded and a booking was created. |
| `expired` | Reservation expired without confirmation. |
| `cancelled` | A Held reservation was cancelled by the customer or invalidated by event cancellation. |

### Rules

- A Held reservation consumes reserved inventory.
- A Confirmed reservation has become a booking and its quantity counts as sold inventory.
- Expired and cancelled Held reservations release their reserved inventory.
- A reservation cannot be confirmed after expiration.
- The initial reservation duration is two minutes.
- Expiration is determined by server-side policy.
- Payment retries do not extend expiration.
- Failed payment attempts leave an otherwise eligible reservation Held.
- A reservation can produce at most one booking.
- Terminal reservation states cannot be reactivated.
- Reservation records are retained after expiration or cancellation.

### Event Cancellation and Held Reservations

When an event is cancelled:

- Every outstanding Held reservation is transitioned to `cancelled`.
- Its reserved inventory is released.
- These transitions and inventory updates happen synchronously in the event cancellation transaction.
- A delayed payment callback must not confirm a reservation belonging to a cancelled event.

## Booking Lifecycle

```mermaid
stateDiagram-v2
    [*] --> Confirmed: Reservation confirmation succeeds

    Confirmed --> [*]
```

A booking is created only after successful reservation confirmation.

### Rules

- A reservation can create at most one booking.
- Individual confirmed-booking cancellation is not supported in the initial version.
- If the associated event is cancelled, a refund is initiated.
- The booking remains a historical record of the confirmed allocation.
- Refund status is tracked separately from booking state.
- A successful refund does not change the booking's historical confirmation state.
- Refunding a booking does not restore sold inventory.

## Payment Lifecycle

### Payment attempt state

```mermaid
stateDiagram-v2
    [*] --> Initializing: Payment attempt claimed for init

    Initializing --> Pending: Checkout session created
    Initializing --> Failed: Initialization failed
    Initializing --> Expired: Init lease or attempt expired

    Pending --> Succeeded: Payment verified as successful
    Pending --> Failed: Payment verified as failed
    Pending --> Expired: Attempt expired

    Succeeded --> [*]
    Failed --> [*]
    Expired --> [*]
```

### Payment provider session state

```mermaid
stateDiagram-v2
    [*] --> Creating: Create checkout session

    Creating --> Created: Provider returns session ID
    Creating --> CreationFailed: Provider request fails

    Created --> Processing: Customer starts payment
    Created --> Expired: Provider session expires

    Processing --> Completed: Provider completes payment
    Processing --> Failed: Provider reports failure
    Processing --> Expired: Session expires or is abandoned

    Completed --> [*]
    Failed --> [*]
    Expired --> [*]
    CreationFailed --> [*]
```

### Late or ineligible payment

```mermaid
stateDiagram-v2
    [*] --> PaymentSucceeded

    PaymentSucceeded --> ConfirmationEligible: Reservation held, unexpired, event active
    PaymentSucceeded --> RefundRequired: Reservation expired or cancelled
    PaymentSucceeded --> RefundRequired: Event cancelled

    ConfirmationEligible --> BookingConfirmed: Atomic confirmation succeeds
    ConfirmationEligible --> RefundRequired: Eligibility lost during processing

    BookingConfirmed --> [*]
    RefundRequired --> [*]
```

A reservation may have multiple payment attempts.

Example:

```text
Reservation
    |
    ├── PaymentAttempt 1: Failed
    ├── PaymentAttempt 2: Failed
    └── PaymentAttempt 3: Succeeded
```

### Rules

- Every payment attempt is recorded separately.
- A failed attempt does not automatically release inventory.
- The reservation remains Held if it is still eligible.
- The customer may retry before expiration.
- A successful payment can confirm the reservation only once.
- A payment attempt cannot successfully confirm an expired, cancelled, or otherwise ineligible reservation.
- Confirmation must also verify that the associated event is still active.
- Confirmation must be coordinated with event cancellation so that a booking cannot be confirmed after cancellation has taken effect.

### Payment webhook event state

Incoming payment webhooks are recorded for deduplication and processing outcome tracking.

```mermaid
stateDiagram-v2
    [*] --> Processing: Valid webhook received

    Processing --> Processed: Event applied
    Processing --> Ignored: Event not actionable
    Processing --> Failed: Processing error

    Processed --> [*]
    Ignored --> [*]
```

- Each provider event ID is processed at most once.
- Late successful payments (for expired or cancelled reservations) are recorded as `processed` and create a pending refund instead of a booking.

## Refund Lifecycle

```mermaid
stateDiagram-v2
    [*] --> Pending: Refund initiated

    Pending --> Processing: Worker claims lease
    Processing --> Succeeded: Refund simulation succeeds
    Processing --> Pending: Transient failure (retry with backoff)
    Processing --> Failed: Permanent failure or max retries

    Failed --> Pending: Retry initiated

    Succeeded --> [*]
```

### Rules

- Event cancellation initiates a refund for every confirmed booking associated with the event.
- The initial version uses simulated refunds.
- Refund records are created for event cancellations (with `booking_id`) and late eligible payments (with `booking_id` nullable).
- Refund processing happens asynchronously via the refund worker with durable leasing (`claim_token`, `claim_expires_at`).
- Refund outcomes are persisted.
- Failed/transient refunds can be retried using the existing refund record.
- Automatic refunds are deduplicated by `(payment_attempt_id, idempotency_key)`.
- A successful refund must not be executed more than once for the same refund operation.
- Refund processing must be idempotent.
- Refund failure does not reactivate the event.
- Refund state is separate from booking state.
- Refund processing does not restore sold inventory.

## Inventory Accounting

For each ticket category:

```text
available = capacity - reserved_quantity - sold_quantity
```

Expected transitions:

| Operation | Reserved | Sold | Available |
| --- | ---: | ---: | ---: |
| New hold of Q | +Q | unchanged | -Q |
| Confirm hold of Q | -Q | +Q | unchanged |
| Expire hold of Q | -Q | unchanged | +Q |
| Cancel Held reservation of Q | -Q | unchanged | +Q |
| Refund confirmed booking | unchanged | unchanged | unchanged |

### Rules

- `capacity` belongs to the ticket category; it is not duplicated in the inventory record.
- Held reservations contribute to `reserved_quantity`.
- Confirmed bookings contribute to `sold_quantity`.
- Expiration and cancellation of Held reservations release reserved inventory exactly once.
- Confirmation moves inventory from reserved to sold without changing available inventory.
- Refunds do not restore sold inventory.
- Individual confirmed-booking cancellation is not supported initially.
- Event cancellation releases inventory for outstanding Held reservations.
- Confirmed bookings remain part of historical sold inventory, even after refunds.
- Every inventory transition must occur atomically with the corresponding reservation or booking state transition.

The inventory invariant is:

```text
reserved_quantity >= 0
sold_quantity >= 0
reserved_quantity + sold_quantity <= capacity
```

The sum of ticket category capacities for an event must not exceed the venue's physical capacity.

## Venue Scheduling Invariant

A venue may host multiple events, but active event intervals must not overlap.

For two event intervals A and B, an overlap exists when:

```text
A.start < B.end AND B.start < A.end
```

Intervals are treated as half-open:

```text
[start, end)
```

Therefore, an event ending at 15:00 and another beginning at 15:00 do not overlap.

### Rules

- Only active events occupy the venue schedule.
- Cancelled events no longer occupy the venue schedule.
- An active event continues occupying its schedule even if its venue is subsequently deactivated.
- Venue deactivation does not automatically cancel existing events.
- The invariant must hold under concurrent event creation and rescheduling, not merely during an application-level availability check.
- PostgreSQL exclusion constraints are the authoritative protection against overlapping schedules.
- Application-level availability checks may provide early feedback but cannot guarantee correctness.

## Concurrency and Transition Guards

Important race conditions must be handled through transactions, appropriate row locking, constraints, and idempotent operations.

### Confirmation vs Expiration

A customer may confirm a reservation at almost the same moment the expiration worker attempts to expire it.

Only one transition must win. Inventory must be updated according to that winning transition.

### Reservation Cancellation vs Expiration

A customer may cancel a reservation while a worker is expiring it.

Only one operation may transition the reservation out of Held and release its inventory.

### Duplicate Worker Execution

Multiple workers must not expire and release inventory for the same reservation twice.

Workers must safely claim work and recheck the reservation's state and expiration before applying a transition.

### Duplicate API Requests

Repeated confirmation requests must not create duplicate bookings or apply inventory transitions more than once.

### Concurrent Venue Scheduling

Two organizers may attempt to schedule overlapping events at the same venue.

Only one scheduling operation must succeed. The database exclusion constraint is authoritative.

### Event Cancellation vs Confirmation

An organizer may cancel an event while a customer is attempting to confirm a reservation.

The system must coordinate both operations so that:

- If confirmation wins first, the booking is created and the event cancellation must account for it when initiating refunds.
- If cancellation wins first, confirmation must fail and the Held reservation must be invalidated.

### Event Cancellation vs Reservation Creation

Event cancellation must coordinate with reservation creation.

A new reservation must not be created after event cancellation has taken effect.

### Event Rescheduling vs Reservation Creation

Rescheduling must coordinate with reservation creation.

If a reservation is created first, the event must no longer qualify for rescheduling. If rescheduling succeeds first, subsequent reservations use the updated event schedule.

### Duplicate Refund Processing

Multiple workers or repeated messages must not cause the same refund operation to execute more than once.

Refund processing must use persisted state and idempotency protections.

## Decisions Finalized

- Event creation state: `active`.
- Event cancellation state: `cancelled`, terminal.
- Event completion: derived from `ends_at`, not persisted.
- Booking availability: separate `open` / `paused` state.
- Pausing bookings: blocks new reservations but does not invalidate existing Held reservations.
- Reservation duration: two minutes.
- Failed payment: reservation remains Held while eligible.
- Payment retries: allowed until reservation expiry.
- Reservation records: retained after expiration and cancellation.
- Individual confirmed-booking cancellation: unsupported.
- Event cancellation: outstanding Held reservations are invalidated synchronously; refunds are initiated for confirmed bookings.
- Refund processing: asynchronous, simulated, persisted, and retryable.
- Refunds do not restore sold inventory.
- Venue scheduling: overlapping active event intervals are prohibited.
- PostgreSQL exclusion constraints enforce venue scheduling correctness.
