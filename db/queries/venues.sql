-- name: GetVenueByID :one
SELECT * FROM venues
WHERE id = $1 LIMIT 1;

-- name: GetVenueBySlug :one
SELECT * FROM venues
WHERE slug = $1 LIMIT 1;

-- name: ListActiveVenues :many
SELECT * FROM venues
WHERE is_active = true
ORDER BY city ASC, name ASC;

-- name: GetPublicVenueByID :one
SELECT * FROM venues
WHERE id = @id
  AND is_active = true
LIMIT 1;

-- name: ListPublicVenues :many
SELECT * FROM venues
WHERE is_active = true
  AND (sqlc.narg(city)::text IS NULL OR lower(city) = lower(sqlc.narg(city)::text))
  AND (
    sqlc.narg(query)::text IS NULL
    OR name ILIKE '%' || sqlc.narg(query)::text || '%'
    OR city ILIKE '%' || sqlc.narg(query)::text || '%'
  )
ORDER BY city ASC, name ASC;

-- name: ListActiveVenueBookingsInWindow :many
SELECT
    id,
    starts_at,
    ends_at
FROM venue_bookings
WHERE venue_id = @venue_id
  AND status = 'active'
  AND schedule_range && tstzrange(@window_start::timestamptz, @window_end::timestamptz, '[)')
ORDER BY starts_at ASC;

-- name: ListPublicVenueEvents :many
SELECT
    e.id,
    e.organizer_profile_id,
    op.display_name AS organizer_display_name,
    e.venue_booking_id,
    e.title,
    e.description,
    e.status,
    e.booking_status,
    vb.starts_at,
    vb.ends_at,
    e.created_at,
    e.updated_at
FROM events e
JOIN venue_bookings vb ON vb.id = e.venue_booking_id
JOIN organizer_profiles op ON op.id = e.organizer_profile_id
WHERE vb.venue_id = @venue_id
  AND vb.status = 'active'
  AND e.status = 'active'
  AND vb.ends_at > now()
ORDER BY vb.starts_at ASC, e.id ASC;

-- name: CreateVenue :one
INSERT INTO venues (
    name,
    slug,
    street_address,
    city,
    state,
    postal_code,
    country_code,
    timezone,
    capacity,
    is_active
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10
)
RETURNING *;
