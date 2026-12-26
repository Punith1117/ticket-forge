-- name: GetEventByID :one
SELECT *
FROM events
WHERE id = $1
LIMIT 1;

-- name: ListAllEventsByVenue :many
SELECT e.*
FROM events e
JOIN venue_bookings vb
    ON vb.id = e.venue_booking_id
WHERE vb.venue_id = $1
ORDER BY vb.starts_at ASC;

-- name: ListPublicEventsByVenue :many
SELECT e.*
FROM events e
JOIN venue_bookings vb
    ON vb.id = e.venue_booking_id
WHERE vb.venue_id = $1
  AND e.status = 'active'
  AND vb.status = 'active'
  AND vb.ends_at > now()
ORDER BY vb.starts_at ASC;

-- name: GetActiveEventByVenueBookingID :one
SELECT *
FROM events
WHERE venue_booking_id = $1
  AND status = 'active'
LIMIT 1;

-- name: CreateEvent :one
INSERT INTO events (
    organizer_profile_id,
    venue_booking_id,
    title,
    description,
    status,
    booking_status
) VALUES (
    $1, $2, $3, $4, $5, $6
)
RETURNING *;

-- name: CreateTicketCategory :one
INSERT INTO ticket_categories (
    event_id,
    name,
    price_minor,
    currency,
    capacity
) VALUES (
$1, $2, $3, 'INR', $4
)
RETURNING *;

-- name: UpdateActiveEventBookingStatus :one
UPDATE events
SET
    booking_status = $2,
    updated_at = NOW()
WHERE id = $1
  AND status = 'active'
RETURNING *;

-- name: CancelEvent :one
UPDATE events
SET
    status = 'cancelled',
    booking_status = 'paused',
    updated_at = clock_timestamp()
WHERE id = @id
  AND organizer_profile_id = @organizer_profile_id
  AND status = 'active'
RETURNING *;

-- name: GetEventCancellationSummary :one
WITH event_scope AS (
    SELECT id, status, booking_status
    FROM events
    WHERE events.id = @id
      AND events.organizer_profile_id = @organizer_profile_id
),
reservation_stats AS (
    SELECT
        COALESCE(COUNT(r.id) FILTER (WHERE r.status = 'cancelled'), 0)::bigint AS cancelled_reservations
    FROM event_scope e
    JOIN ticket_categories tc ON tc.event_id = e.id
    JOIN reservations r ON r.ticket_category_id = tc.id
),
booking_stats AS (
    SELECT
        COALESCE(COUNT(b.id), 0)::bigint AS total_bookings,
        COALESCE(COUNT(b.id) FILTER (WHERE b.status = 'cancelled'), 0)::bigint AS cancelled_bookings
    FROM event_scope e
    JOIN ticket_categories tc ON tc.event_id = e.id
    JOIN reservations r ON r.ticket_category_id = tc.id
    JOIN bookings b ON b.reservation_id = r.id
),
refund_stats AS (
    SELECT
        COALESCE(COUNT(rf.id) FILTER (WHERE rf.status = 'pending'), 0)::bigint AS refunds_pending,
        COALESCE(COUNT(rf.id) FILTER (WHERE rf.status = 'processing'), 0)::bigint AS refunds_processing,
        COALESCE(COUNT(rf.id) FILTER (WHERE rf.status = 'succeeded'), 0)::bigint AS refunds_succeeded,
        COALESCE(COUNT(rf.id) FILTER (WHERE rf.status = 'failed'), 0)::bigint AS refunds_failed,
        COALESCE(SUM(rf.amount_minor) FILTER (WHERE rf.status = 'succeeded'), 0)::bigint AS total_refunded_amount_minor
    FROM event_scope e
    JOIN ticket_categories tc ON tc.event_id = e.id
    JOIN reservations r ON r.ticket_category_id = tc.id
    JOIN payment_attempts pa ON pa.reservation_id = r.id
    JOIN refunds rf ON rf.payment_attempt_id = pa.id
)
SELECT
    e.id AS event_id,
    e.status AS event_status,
    e.booking_status,
    COALESCE(bs.total_bookings, 0)::bigint AS total_bookings,
    COALESCE(bs.cancelled_bookings, 0)::bigint AS cancelled_bookings,
    COALESCE(rs.cancelled_reservations, 0)::bigint AS cancelled_reservations,
    COALESCE(rfs.refunds_pending, 0)::bigint AS refunds_pending,
    COALESCE(rfs.refunds_processing, 0)::bigint AS refunds_processing,
    COALESCE(rfs.refunds_succeeded, 0)::bigint AS refunds_succeeded,
    COALESCE(rfs.refunds_failed, 0)::bigint AS refunds_failed,
    COALESCE(rfs.total_refunded_amount_minor, 0)::bigint AS total_refunded_amount_minor
FROM event_scope e
LEFT JOIN reservation_stats rs ON true
LEFT JOIN booking_stats bs ON true
LEFT JOIN refund_stats rfs ON true;

-- name: GetReservationLifecycleReference :one
SELECT
    r.id AS reservation_id,
    r.ticket_category_id,
    tc.event_id
FROM reservations AS r
JOIN ticket_categories AS tc
    ON tc.id = r.ticket_category_id
WHERE r.id = $1;

-- name: ListPublicEvents :many
SELECT
    e.id,
    e.title,
    e.description,
    e.status,
    e.booking_status,
    e.created_at,
    e.updated_at,
    vb.starts_at,
    vb.ends_at,
    v.id AS venue_id,
    v.name AS venue_name,
    v.slug AS venue_slug,
    v.city AS venue_city,
    v.state AS venue_state,
    v.timezone AS venue_timezone,
    op.id AS organizer_id,
    op.display_name AS organizer_display_name
FROM events e
JOIN venue_bookings vb ON vb.id = e.venue_booking_id
JOIN venues v ON v.id = vb.venue_id
JOIN organizer_profiles op ON op.id = e.organizer_profile_id
WHERE e.status = 'active'
  AND vb.status = 'active'
  AND vb.ends_at > now()
  AND (
    sqlc.narg(query)::text IS NULL
    OR e.title ILIKE '%' || sqlc.narg(query)::text || '%'
    OR e.description ILIKE '%' || sqlc.narg(query)::text || '%'
  )
  AND (sqlc.narg(city)::text IS NULL OR lower(v.city) = lower(sqlc.narg(city)::text))
  AND (sqlc.narg(venue_id)::uuid IS NULL OR vb.venue_id = sqlc.narg(venue_id)::uuid)
  AND (sqlc.narg(organizer_id)::uuid IS NULL OR e.organizer_profile_id = sqlc.narg(organizer_id)::uuid)
  AND (sqlc.narg(starts_after)::timestamptz IS NULL OR vb.starts_at >= sqlc.narg(starts_after)::timestamptz)
  AND (sqlc.narg(starts_before)::timestamptz IS NULL OR vb.starts_at <= sqlc.narg(starts_before)::timestamptz)
  AND (sqlc.narg(booking_status)::text IS NULL OR e.booking_status = sqlc.narg(booking_status)::text)
ORDER BY
  CASE WHEN sqlc.narg(sort)::text = 'starts_at_desc' THEN vb.starts_at END DESC,
  CASE WHEN sqlc.narg(sort)::text = 'created_at_desc' THEN e.created_at END DESC,
  CASE WHEN COALESCE(sqlc.narg(sort)::text, 'starts_at_asc') = 'starts_at_asc' THEN vb.starts_at END ASC,
  e.id ASC;

-- name: GetPublicEventByID :one
SELECT
    e.id,
    e.title,
    e.description,
    e.status,
    e.booking_status,
    e.created_at,
    e.updated_at,
    vb.starts_at,
    vb.ends_at,
    v.id AS venue_id,
    v.name AS venue_name,
    v.slug AS venue_slug,
    v.street_address AS venue_street_address,
    v.city AS venue_city,
    v.state AS venue_state,
    v.postal_code AS venue_postal_code,
    v.timezone AS venue_timezone,
    op.id AS organizer_id,
    op.display_name AS organizer_display_name
FROM events e
JOIN venue_bookings vb ON vb.id = e.venue_booking_id
JOIN venues v ON v.id = vb.venue_id
JOIN organizer_profiles op ON op.id = e.organizer_profile_id
WHERE e.id = @id
  AND e.status = 'active'
  AND vb.status = 'active'
LIMIT 1;

-- name: ListEventTicketCategoriesWithAvailability :many
SELECT
    tc.id,
    tc.event_id,
    tc.name,
    tc.price_minor,
    tc.currency,
    tc.capacity,
    tc.is_active,
    i.reserved_quantity,
    i.sold_quantity,
    (tc.capacity - i.reserved_quantity - i.sold_quantity)::integer AS available_quantity,
    tc.created_at,
    tc.updated_at
FROM ticket_categories tc
JOIN inventory i ON i.ticket_category_id = tc.id
JOIN events e ON e.id = tc.event_id
WHERE tc.event_id = @event_id
  AND tc.is_active = true
  AND e.status = 'active'
ORDER BY tc.price_minor ASC, tc.created_at ASC;

-- name: GetEventAvailabilitySummary :one
SELECT
    e.id AS event_id,
    e.status,
    e.booking_status,
    vb.starts_at,
    vb.ends_at,
    COALESCE(SUM(tc.capacity), 0)::bigint AS total_capacity,
    COALESCE(SUM(i.reserved_quantity), 0)::bigint AS total_reserved,
    COALESCE(SUM(i.sold_quantity), 0)::bigint AS total_sold,
    COALESCE(SUM(tc.capacity - i.reserved_quantity - i.sold_quantity), 0)::bigint AS total_available
FROM events e
JOIN venue_bookings vb ON vb.id = e.venue_booking_id
LEFT JOIN ticket_categories tc ON tc.event_id = e.id AND tc.is_active = true
LEFT JOIN inventory i ON i.ticket_category_id = tc.id
WHERE e.id = @event_id
  AND e.status = 'active'
  AND vb.status = 'active'
GROUP BY e.id, e.status, e.booking_status, vb.starts_at, vb.ends_at;

-- name: ListPublicEventsByOrganizer :many
SELECT
    e.id,
    e.title,
    e.description,
    e.status,
    e.booking_status,
    e.created_at,
    e.updated_at,
    vb.starts_at,
    vb.ends_at,
    v.id AS venue_id,
    v.name AS venue_name,
    v.slug AS venue_slug,
    v.city AS venue_city,
    v.state AS venue_state,
    v.timezone AS venue_timezone
FROM events e
JOIN venue_bookings vb ON vb.id = e.venue_booking_id
JOIN venues v ON v.id = vb.venue_id
JOIN organizer_profiles op ON op.id = e.organizer_profile_id
WHERE e.organizer_profile_id = @organizer_profile_id
  AND op.status = 'active'
  AND e.status = 'active'
  AND vb.status = 'active'
  AND vb.ends_at > now()
ORDER BY vb.starts_at ASC, e.id ASC;

-- name: ListEventsByOrganizerProfile :many
SELECT
    e.id,
    e.organizer_profile_id,
    e.venue_booking_id,
    e.title,
    e.description,
    e.status,
    e.booking_status,
    e.created_at,
    e.updated_at,
    vb.starts_at,
    vb.ends_at,
    v.id AS venue_id,
    v.name AS venue_name,
    v.city AS venue_city
FROM events e
JOIN venue_bookings vb ON vb.id = e.venue_booking_id
JOIN venues v ON v.id = vb.venue_id
WHERE e.organizer_profile_id = @organizer_profile_id
ORDER BY e.created_at DESC, e.id DESC;

-- name: GetEventForOrganizer :one
SELECT
    e.id,
    e.organizer_profile_id,
    e.venue_booking_id,
    e.title,
    e.description,
    e.status,
    e.booking_status,
    e.created_at,
    e.updated_at,
    vb.starts_at,
    vb.ends_at,
    v.id AS venue_id,
    v.name AS venue_name,
    v.city AS venue_city,
    v.timezone AS venue_timezone
FROM events e
JOIN venue_bookings vb ON vb.id = e.venue_booking_id
JOIN venues v ON v.id = vb.venue_id
WHERE e.id = @id
  AND e.organizer_profile_id = @organizer_profile_id
LIMIT 1;

-- name: ListTicketCategoriesWithInventoryForEvent :many
SELECT
    tc.id,
    tc.event_id,
    tc.name,
    tc.price_minor,
    tc.currency,
    tc.capacity,
    tc.is_active,
    i.reserved_quantity,
    i.sold_quantity,
    (tc.capacity - i.reserved_quantity - i.sold_quantity)::integer AS available_quantity,
    tc.created_at,
    tc.updated_at
FROM ticket_categories tc
JOIN inventory i ON i.ticket_category_id = tc.id
WHERE tc.event_id = @event_id
ORDER BY tc.price_minor ASC, tc.created_at ASC;
