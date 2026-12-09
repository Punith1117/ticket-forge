-- ============================================================
-- BOOKINGS
-- ============================================================

-- name: CreateBooking :one
INSERT INTO bookings (
    id,
    reservation_id,
    payment_attempt_id,
    customer_id,
    quantity,
    unit_price_minor,
    total_price_minor,
    currency,
    status,
    confirmed_at
) VALUES (
    @id,
    @reservation_id,
    @payment_attempt_id,
    @customer_id,
    @quantity,
    @unit_price_minor,
    @total_price_minor,
    @currency,
    'confirmed',
    clock_timestamp()
)
RETURNING *;

-- name: GetBookingByReservationID :one
SELECT *
FROM bookings
WHERE reservation_id = @reservation_id
LIMIT 1;

-- name: GetBookingByID :one
SELECT *
FROM bookings
WHERE id = @id
LIMIT 1;

-- name: GetConfirmedBookingsForEventBatch :many
SELECT
    b.id,
    b.reservation_id,
    b.payment_attempt_id,
    b.customer_id,
    b.total_price_minor,
    b.currency
FROM bookings b
JOIN reservations r ON r.id = b.reservation_id
JOIN ticket_categories tc ON tc.id = r.ticket_category_id
WHERE tc.event_id = @event_id
  AND b.status = 'confirmed'
ORDER BY b.id ASC
LIMIT @limit_count
FOR UPDATE OF b SKIP LOCKED;

-- name: CancelBookingsBatch :execrows
UPDATE bookings
SET
    status = 'cancelled'
WHERE id = ANY(@booking_ids::uuid[]);

-- name: ListBookingsByCustomer :many
SELECT
    b.id,
    b.reservation_id,
    b.payment_attempt_id,
    b.customer_id,
    b.quantity,
    b.unit_price_minor,
    b.total_price_minor,
    b.currency,
    b.status,
    b.confirmed_at,
    b.created_at,
    tc.id AS ticket_category_id,
    tc.name AS ticket_category_name,
    e.id AS event_id,
    e.title AS event_title,
    e.status AS event_status,
    vb.starts_at AS event_starts_at,
    vb.ends_at AS event_ends_at,
    v.id AS venue_id,
    v.name AS venue_name,
    v.city AS venue_city
FROM bookings b
JOIN reservations r ON r.id = b.reservation_id
JOIN ticket_categories tc ON tc.id = r.ticket_category_id
JOIN events e ON e.id = tc.event_id
JOIN venue_bookings vb ON vb.id = e.venue_booking_id
JOIN venues v ON v.id = vb.venue_id
WHERE b.customer_id = @customer_id
  AND (sqlc.narg(status)::text IS NULL OR b.status = sqlc.narg(status)::text)
ORDER BY b.confirmed_at DESC, b.id DESC;

-- name: GetBookingByIDForCustomer :one
SELECT
    b.id,
    b.reservation_id,
    b.payment_attempt_id,
    b.customer_id,
    b.quantity,
    b.unit_price_minor,
    b.total_price_minor,
    b.currency,
    b.status,
    b.confirmed_at,
    b.created_at,
    tc.id AS ticket_category_id,
    tc.name AS ticket_category_name,
    e.id AS event_id,
    e.title AS event_title,
    e.status AS event_status,
    vb.starts_at AS event_starts_at,
    vb.ends_at AS event_ends_at,
    v.id AS venue_id,
    v.name AS venue_name,
    v.city AS venue_city
FROM bookings b
JOIN reservations r ON r.id = b.reservation_id
JOIN ticket_categories tc ON tc.id = r.ticket_category_id
JOIN events e ON e.id = tc.event_id
JOIN venue_bookings vb ON vb.id = e.venue_booking_id
JOIN venues v ON v.id = vb.venue_id
WHERE b.id = @id
  AND b.customer_id = @customer_id
LIMIT 1;
