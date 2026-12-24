# Entity-Relationship Model

**Status:** Accepted  
**Scope:** Current PostgreSQL Schema (Migrations 00001–00017)

## ER Diagram

```mermaid
erDiagram
    users {
        uuid id PK
        text email UK
        text password_hash
        text display_name
        timestamptz email_verified_at
        timestamptz created_at
        timestamptz updated_at
    }

    organizer_profiles {
        uuid id PK
        uuid user_id FK,UK
        text display_name
        text status
        timestamptz created_at
        timestamptz updated_at
    }

    sessions {
        uuid id PK
        uuid user_id FK
        text token_hash UK
        timestamptz idle_expires_at
        timestamptz absolute_expires_at
        timestamptz last_activity_at
        timestamptz created_at
        timestamptz revoked_at
    }

    registration_verification_challenges {
        uuid id PK
        text email
        text token_hash UK
        timestamptz expires_at
        timestamptz consumed_at
        timestamptz created_at
    }

    password_reset_tokens {
        uuid id PK
        uuid user_id FK
        text token_hash UK
        timestamptz expires_at
        timestamptz used_at
        timestamptz created_at
    }

    venues {
        uuid id PK
        text name
        text slug UK
        text street_address
        text city
        text state
        text postal_code
        char country_code
        text timezone
        integer capacity
        boolean is_active
        timestamptz created_at
        timestamptz updated_at
    }

    venue_bookings {
        uuid id PK
        uuid organizer_profile_id FK
        uuid venue_id FK
        timestamptz starts_at
        timestamptz ends_at
        text status
        tstzrange schedule_range
        timestamptz created_at
        timestamptz updated_at
    }

    events {
        uuid id PK
        uuid organizer_profile_id FK
        uuid venue_booking_id FK
        text title
        text description
        text status
        text booking_status
        timestamptz created_at
        timestamptz updated_at
    }

    ticket_categories {
        uuid id PK
        uuid event_id FK
        text name
        bigint price_minor
        char currency
        integer capacity
        boolean is_active
        timestamptz created_at
        timestamptz updated_at
    }

    inventory {
        uuid ticket_category_id PK,FK
        integer reserved_quantity
        integer sold_quantity
        timestamptz updated_at
    }

    reservations {
        uuid id PK
        uuid customer_id FK
        uuid ticket_category_id FK
        integer quantity
        bigint unit_price_minor
        bigint total_price_minor
        char currency
        text status
        text cancellation_reason
        timestamptz expires_at
        timestamptz created_at
        timestamptz updated_at
    }

    payment_attempts {
        uuid id PK
        uuid reservation_id FK
        text provider
        text provider_order_reference
        text provider_checkout_session_id
        text checkout_url
        bigint amount_minor
        char currency
        text status
        text provider_reference
        text failure_reason
        uuid init_claim_token
        timestamptz init_lease_expires_at
        timestamptz expires_at
        timestamptz attempted_at
        timestamptz completed_at
    }

    payment_webhook_events {
        uuid id PK
        text provider
        text provider_event_id
        uuid payment_attempt_id FK
        text event_type
        jsonb payload
        text processing_status
        timestamptz received_at
        timestamptz processed_at
    }

    bookings {
        uuid id PK
        uuid reservation_id FK,UK
        uuid payment_attempt_id FK,UK
        uuid customer_id FK
        integer quantity
        bigint unit_price_minor
        bigint total_price_minor
        char currency
        text status
        timestamptz confirmed_at
        timestamptz created_at
    }

    refunds {
        uuid id PK
        uuid booking_id FK
        uuid payment_attempt_id FK
        bigint amount_minor
        char currency
        text status
        text idempotency_key
        text provider_refund_reference
        integer attempts
        timestamptz next_attempt_at
        uuid claim_token
        timestamptz claim_expires_at
        timestamptz last_attempt_at
        text last_error
        text failure_reason
        timestamptz created_at
        timestamptz completed_at
    }

    idempotency_records {
        uuid id PK
        uuid user_id FK
        text operation
        text idempotency_key
        text request_hash
        integer response_status
        jsonb response_body
        timestamptz created_at
    }

    rate_limit_buckets {
        text key PK
        bigint tokens
        timestamptz last_refill_at
        timestamptz updated_at
    }

    outbox_events {
        uuid id PK
        text aggregate_type
        uuid aggregate_id
        text event_type
        jsonb payload
        timestamptz occurred_at
        timestamptz published_at
        integer attempts
        text status
        timestamptz next_attempt_at
        uuid claim_token
        timestamptz claimed_at
        timestamptz claim_expires_at
        timestamptz last_attempt_at
        timestamptz processed_at
        text last_error
        text provider_message_id
    }

    users ||--o| organizer_profiles : may_have
    users ||--o{ sessions : has
    users ||--o{ password_reset_tokens : requests
    organizer_profiles ||--o{ venue_bookings : books
    venues ||--o{ venue_bookings : hosts
    venue_bookings ||--o| events : schedules
    organizer_profiles ||--o{ events : organizes
    events ||--o{ ticket_categories : offers
    ticket_categories ||--|| inventory : tracks
    users ||--o{ reservations : places
    ticket_categories ||--o{ reservations : allocates
    reservations ||--o{ payment_attempts : has
    payment_attempts ||--o{ payment_webhook_events : receives
    payment_attempts ||--o{ refunds : refunds
    reservations ||--o| bookings : confirms_into
    payment_attempts ||--o| bookings : settles
    users ||--o{ bookings : owns
    bookings ||--o{ refunds : has
    users ||--o{ idempotency_records : creates
```

> [!NOTE]
> `registration_verification_challenges` stores verification tokens keyed by email address and intentionally has no foreign key to `users` because challenges precede user account creation in the email-first registration flow.
> `outbox_events` is an asynchronous transactional outbox keyed by `(aggregate_type, aggregate_id)` and has no direct foreign key constraints.

---

## Implementation Status by Table

To distinguish what is operational in the codebase versus schema-only:

| Table | Status | Description |
| --- | --- | --- |
| `users` | **Implemented** | Account creation on email verification, Argon2id password hash verification, unique normalized email constraint. |
| `sessions` | **Implemented** | Stateful session persistence, SHA-256 token hashing, idle & absolute expiry, sliding idle refresh, revocation timestamp. |
| `registration_verification_challenges` | **Implemented** | Challenge generation, encrypted outbox payload delivery, hash lookup, 24h expiration, single-use `consumed_at`. |
| `password_reset_tokens` | **Implemented** | Token generation, encrypted outbox payload delivery, 20-min expiration, single-use `used_at`, session revocation on reset. |
| `outbox_events` | **Implemented** | Outbox pattern persistence, batch claim with leases (`claim_token`, `claim_expires_at`), retry backoff with jitter, dead-letter `failed` marking. |
| `rate_limit_buckets` | **Implemented** | PostgreSQL token-bucket rate limiting with atomic refill/consume updates (migration 00009). |
| `organizer_profiles` | **Implemented** | Self-service organizer activation and resource ownership checks. |
| `venues` | **Implemented** | Platform-managed venue catalog queries and HTTP endpoints. |
| `venue_bookings` | **Implemented** | Organizer venue scheduling with GiST temporal exclusion constraint (migration 00011). |
| `events` | **Implemented** | Event lifecycle tied to `venue_bookings`, booking availability controls, and cancellation worker (migrations 00011, 00012, 00017). |
| `ticket_categories` | **Implemented** | Event ticket category definitions and capacity allocation. |
| `inventory` | **Implemented** | Atomic reservation holds, releases, and sold quantity accounting. |
| `reservations` | **Implemented** | 2-minute held reservations, lazy expiration, background expiration worker, and cancellation indexes (migration 00017). |
| `payment_attempts` | **Implemented** | Simulated payment initialization lifecycle (`initializing`, `pending`, `succeeded`, `failed`, `expired`) and session metadata (migrations 00013, 00015). |
| `payment_webhook_events` | **Implemented** | Durable webhook deduplication and processing status tracking (migrations 00014, 00016). |
| `bookings` | **Implemented** | Confirmed booking records linked to `reservation_id` and `payment_attempt_id` (migrations 00015, 00017). |
| `refunds` | **Implemented** | Asynchronous refund worker with leasing, retries, and `idempotency_key` deduplication (migrations 00013, 00016). |
| `idempotency_records` | **Implemented** | Request payload hashing and duplicate response replay (migration 00010 removed `expires_at`). |

---

## Modeling Notes

### Users, Authentication, and Sessions

- **Email-first registration:** Accounts are created only after the customer completes registration with a valid verification challenge. The `users` table therefore contains only verified users (`email_verified_at` is `NOT NULL DEFAULT now()`).
- **Normalized emails:** Enforced via `CONSTRAINT chk_users_email_normalized CHECK (email = lower(trim(email)) AND length(email) > 0)` and `uq_users_email UNIQUE (email)`.
- **Sessions:** Stateful sessions store a 64-character hex SHA-256 hash of the 256-bit secure random cookie token. They enforce both a 30-minute idle expiration and a 7-day absolute lifetime (`chk_sessions_expiry_order CHECK (absolute_expires_at >= idle_expires_at)`). Revocation is tracked via `revoked_at timestamptz`.
- **Challenges:** `registration_verification_challenges` tracks unauthenticated email challenges with a 64-character token hash, 24-hour expiration, and single-use `consumed_at`.

### Organizer Profiles

- A user can have zero or one organizer profile via a `UNIQUE` foreign key on `user_id`.
- Every registered user can act as a customer. An organizer profile grants event-management capabilities.
- Status values are constrained to `('active', 'suspended')`.

### Venues

- Venues are platform-managed catalog entries and are not owned by organizers.
- A venue stores name, unique URL slug, structured address fields (`street_address`, `city`, `state`, `postal_code`, `country_code`), IANA timezone (validated via PostgreSQL `now() AT TIME ZONE timezone IS NOT NULL`), physical capacity, and active status (`is_active`).
- Postal code is validated as 6 digits (`^[0-9]{6}$`), and country code is `'IN'`.
- A composite unique index on `(lower(trim(name)), lower(trim(city)))` prevents duplicate venue records.
- Deactivating a venue does not cancel existing scheduled events.

### Venue Bookings and Events

- `venue_bookings` own the venue and scheduled interval (`starts_at`, `ends_at`, and generated `schedule_range tstzrange(starts_at, ends_at, '[)')`).
- Venue scheduling conflicts are prevented at the database level by `venue_bookings_venue_no_overlap EXCLUDE USING gist (venue_id WITH =, schedule_range WITH &&) WHERE (status = 'active')` (moved from `events` in migration 00011).
- Each event references a `venue_booking_id` with a composite foreign key `(venue_booking_id, organizer_profile_id)` ensuring both belong to the same organizer.
- A partial unique index `uq_events_active_venue_booking` allows at most one active event per venue booking.
- The persisted event lifecycle states are `active` and `cancelled`, and booking availability states are `open` and `paused`.
- Event sales windows (`sales_start_at`, `sales_end_at`) were removed in migration 00012.
- Event completion is derived from time (`now() >= venue_bookings.ends_at`) and is not a persisted column status.

### Ticket Categories and Inventory

- Each ticket category belongs to an event.
- Currency is constrained to `'INR'`, and prices are stored in minor units (`price_minor bigint >= 0`).
- Each ticket category has a 1:1 `inventory` row with `reserved_quantity` and `sold_quantity`.
- Derived available quantity: `capacity - reserved_quantity - sold_quantity`.
- The aggregate invariant `SUM(ticket_categories.capacity) <= venues.capacity` must be enforced transactionally.

### Reservations, Payment Attempts, Bookings, and Refunds

- `reservations` track temporary holds (status: `'held'`, `'confirmed'`, `'expired'`, `'cancelled'`). Partial indexes support expiry sweeping and batch cancellation.
- `payment_attempts` track checkout initialization and payment outcomes (`'initializing'`, `'pending'`, `'succeeded'`, `'failed'`, `'expired'`), provider identifiers, checkout session metadata, and initialization leases (`init_claim_token`, `init_lease_expires_at`). A partial unique index allows at most one active (`'initializing'` or `'pending'`) attempt per reservation.
- `payment_webhook_events` deduplicate incoming webhooks by `(provider, provider_event_id)` and track `processing_status` (`'processing'`, `'processed'`, `'ignored'`, `'failed'`).
- `bookings` originate from a reservation via a `UNIQUE` foreign key on `reservation_id` and reference the settling `payment_attempt_id` (unique when not null).
- `refunds` reference `payment_attempt_id` (with nullable `booking_id` for late payments that never produced a booking), track worker leasing and retry fields (`attempts`, `next_attempt_at`, `claim_token`, `claim_expires_at`, `last_attempt_at`, `last_error`), and use `idempotency_key` for deduplication (partial unique index on `(payment_attempt_id, idempotency_key)` when non-empty).

### Idempotency Records and Outbox Events

- `idempotency_records` enforce uniqueness on `(user_id, operation, idempotency_key)` to guarantee safe client retries.
- `outbox_events` implements the transactional outbox pattern. Status transitions: `'pending'` -> `'processing'` (with lease token/expiry) -> `'published'` or `'failed'`. Filtered indexes support claiming pending events and recovering expired leases.

---

## Important Database Invariants

1. Every event references a venue booking belonging to the same organizer profile (`fk_events_venue_booking_organizer`).
2. Active venue bookings at the same venue cannot have overlapping scheduled intervals (`venue_bookings_venue_no_overlap`), and each venue booking can have at most one active event.
3. Total allocated capacity across an event's ticket categories must not exceed venue physical capacity.
4. Available inventory must never become negative (`reserved_quantity >= 0`, `sold_quantity >= 0`).
5. A reservation can produce at most one confirmed booking (`bookings.reservation_id UNIQUE`).
6. At most one active (`initializing` or `pending`) payment attempt can exist per reservation.
7. Refunds are deduplicated per `(payment_attempt_id, idempotency_key)` when `idempotency_key` is non-empty.
8. Session token hashes are 64-character lowercase hexadecimal strings (`chk_sessions_token_hash`).
9. Sessions cannot authenticate if expired (`idle_expires_at <= now()` or `absolute_expires_at <= now()`) or revoked (`revoked_at IS NOT NULL`).
10. Registration challenges cannot be consumed twice (`consumed_at IS NULL` check upon consumption).
11. Outbox processing leases guarantee exclusive single-worker processing per event batch.
