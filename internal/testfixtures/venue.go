package testfixtures

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Venue represents a persisted venue record.
type Venue struct {
	ID            string
	Name          string
	Slug          string
	StreetAddress string
	City          string
	State         string
	PostalCode    string
	CountryCode   string
	Timezone      string
	Capacity      int32
	IsActive      bool
}

// GetActiveVenue returns the first active venue ordered by ID, failing the test
// if none exists.
func GetActiveVenue(t *testing.T, ctx context.Context, db DBTX) Venue {
	t.Helper()

	v, err := findActiveVenue(ctx, db)
	if err != nil {
		t.Fatalf("testfixtures: failed to retrieve active venue: %v", err)
	}

	return v
}

func findActiveVenue(ctx context.Context, db DBTX) (Venue, error) {
	var v Venue
	err := db.QueryRow(ctx, `
		SELECT
			id::text,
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
		FROM venues
		WHERE is_active = true
		ORDER BY id
		LIMIT 1
	`).Scan(
		&v.ID,
		&v.Name,
		&v.Slug,
		&v.StreetAddress,
		&v.City,
		&v.State,
		&v.PostalCode,
		&v.CountryCode,
		&v.Timezone,
		&v.Capacity,
		&v.IsActive,
	)
	return v, err
}

// VenueBuilder builds and persists venue records for tests.
type VenueBuilder struct {
	db            DBTX
	id            string
	name          string
	slug          string
	streetAddress string
	city          string
	state         string
	postalCode    string
	countryCode   string
	timezone      string
	capacity      int32
	isActive      bool
}

// NewVenue returns a VenueBuilder with sensible defaults.
func NewVenue(db DBTX) *VenueBuilder {
	suffix := uniqueSuffix()
	return &VenueBuilder{
		db:            db,
		name:          "Test Venue " + suffix[:8],
		slug:          "test-venue-" + suffix,
		streetAddress: "100 Test Street",
		city:          "Bengaluru",
		state:         "Karnataka",
		postalCode:    "560001",
		countryCode:   "IN",
		timezone:      "Asia/Kolkata",
		capacity:      1000,
		isActive:      true,
	}
}

// WithID sets an explicit UUID for the venue.
func (b *VenueBuilder) WithID(id string) *VenueBuilder {
	b.id = id
	return b
}

// WithName sets the venue name.
func (b *VenueBuilder) WithName(name string) *VenueBuilder {
	b.name = name
	return b
}

// WithSlug sets the venue slug.
func (b *VenueBuilder) WithSlug(slug string) *VenueBuilder {
	b.slug = slug
	return b
}

// WithCity sets the venue city.
func (b *VenueBuilder) WithCity(city string) *VenueBuilder {
	b.city = city
	return b
}

// WithCapacity sets the venue capacity.
func (b *VenueBuilder) WithCapacity(capacity int32) *VenueBuilder {
	b.capacity = capacity
	return b
}

// WithActive sets whether the venue is active.
func (b *VenueBuilder) WithActive(active bool) *VenueBuilder {
	b.isActive = active
	return b
}

// Create inserts the venue into the database and returns the persisted Venue.
func (b *VenueBuilder) Create(t *testing.T, ctx context.Context) Venue {
	t.Helper()

	id := b.id
	if id == "" {
		id = uuid.NewString()
	}

	var out Venue
	err := b.db.QueryRow(ctx, `
		INSERT INTO venues (
			id, name, slug, street_address, city, state,
			postal_code, country_code, timezone, capacity, is_active
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		RETURNING
			id::text, name, slug, street_address, city, state,
			postal_code, country_code, timezone, capacity, is_active
	`,
		id, b.name, b.slug, b.streetAddress, b.city, b.state,
		b.postalCode, b.countryCode, b.timezone, b.capacity, b.isActive,
	).Scan(
		&out.ID,
		&out.Name,
		&out.Slug,
		&out.StreetAddress,
		&out.City,
		&out.State,
		&out.PostalCode,
		&out.CountryCode,
		&out.Timezone,
		&out.Capacity,
		&out.IsActive,
	)
	if err != nil {
		t.Fatalf("testfixtures: failed to create venue: %v", err)
	}

	return out
}

// VenueBooking represents a persisted venue_bookings record.
type VenueBooking struct {
	ID                 string
	OrganizerProfileID string
	VenueID            string
	StartsAt           time.Time
	EndsAt             time.Time
	Status             string
}

// VenueBookingBuilder builds and persists venue booking records for tests.
type VenueBookingBuilder struct {
	db          DBTX
	id          string
	organizerID string
	venueID     string
	startsAt    time.Time
	endsAt      time.Time
	duration    time.Duration
	status      string
}

// NewVenueBooking returns a VenueBookingBuilder with sensible defaults.
func NewVenueBooking(db DBTX) *VenueBookingBuilder {
	return &VenueBookingBuilder{
		db:       db,
		duration: time.Hour,
		status:   "active",
	}
}

// WithID sets an explicit UUID for the venue booking.
func (b *VenueBookingBuilder) WithID(id string) *VenueBookingBuilder {
	b.id = id
	return b
}

// WithOrganizerID associates the venue booking with an existing organizer profile.
func (b *VenueBookingBuilder) WithOrganizerID(organizerID string) *VenueBookingBuilder {
	b.organizerID = organizerID
	return b
}

// WithVenueID associates the venue booking with an existing venue.
func (b *VenueBookingBuilder) WithVenueID(venueID string) *VenueBookingBuilder {
	b.venueID = venueID
	return b
}

// WithStartsAt sets the booking start timestamp.
func (b *VenueBookingBuilder) WithStartsAt(startsAt time.Time) *VenueBookingBuilder {
	b.startsAt = startsAt.UTC()
	return b
}

// WithEndsAt sets the booking end timestamp.
func (b *VenueBookingBuilder) WithEndsAt(endsAt time.Time) *VenueBookingBuilder {
	b.endsAt = endsAt.UTC()
	return b
}

// WithDuration sets the booking duration relative to StartsAt (default 1h).
func (b *VenueBookingBuilder) WithDuration(d time.Duration) *VenueBookingBuilder {
	b.duration = d
	return b
}

// WithStatus sets the booking status (default "active").
func (b *VenueBookingBuilder) WithStatus(status string) *VenueBookingBuilder {
	b.status = status
	return b
}

// Create inserts the venue booking into the database, provisioning a default
// organizer, active venue, and non-overlapping future schedule slot if omitted.
func (b *VenueBookingBuilder) Create(t *testing.T, ctx context.Context) VenueBooking {
	t.Helper()

	organizerID := b.organizerID
	if organizerID == "" {
		organizerID = NewOrganizer(b.db).Create(t, ctx).ID
	}

	venueID := b.venueID
	if venueID == "" {
		v, err := findActiveVenue(ctx, b.db)
		if errors.Is(err, pgx.ErrNoRows) {
			venueID = NewVenue(b.db).Create(t, ctx).ID
		} else if err != nil {
			t.Fatalf("testfixtures: failed to look up active venue: %v", err)
		} else {
			venueID = v.ID
		}
	}

	startsAt := b.startsAt
	if startsAt.IsZero() {
		err := b.db.QueryRow(ctx, `
			SELECT
				GREATEST(
					COALESCE(MAX(ends_at), now()),
					now() + interval '30 days'
				) + interval '1 hour'
			FROM venue_bookings
			WHERE venue_id = $1
			  AND status = 'active'
		`, venueID).Scan(&startsAt)
		if err != nil {
			t.Fatalf("testfixtures: failed to calculate venue booking schedule for venue %s: %v", venueID, err)
		}
	}

	endsAt := b.endsAt
	if endsAt.IsZero() {
		endsAt = startsAt.Add(b.duration)
	}
	if !endsAt.After(startsAt) {
		t.Fatalf("testfixtures: venue booking endsAt (%s) must be after startsAt (%s)", endsAt, startsAt)
	}

	id := b.id
	if id == "" {
		id = uuid.NewString()
	}

	var out VenueBooking
	err := b.db.QueryRow(ctx, `
		INSERT INTO venue_bookings (
			id,
			organizer_profile_id,
			venue_id,
			starts_at,
			ends_at,
			status
		)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id::text, organizer_profile_id::text, venue_id::text, starts_at, ends_at, status
	`, id, organizerID, venueID, startsAt, endsAt, b.status).Scan(
		&out.ID,
		&out.OrganizerProfileID,
		&out.VenueID,
		&out.StartsAt,
		&out.EndsAt,
		&out.Status,
	)
	if err != nil {
		t.Fatalf("testfixtures: failed to create venue booking: %v", err)
	}

	return out
}

// NextAvailableSlot returns a non-overlapping future start time for the given venue.
func NextAvailableSlot(t *testing.T, ctx context.Context, db DBTX, venueID string, minOffset time.Duration) time.Time {
	t.Helper()

	var latestEnd time.Time
	err := db.QueryRow(ctx, fmt.Sprintf(`
		SELECT COALESCE(MAX(ends_at), now() + make_interval(secs => $2))
		FROM venue_bookings
		WHERE venue_id = $1
		  AND status = 'active'
	`), venueID, minOffset.Seconds()).Scan(&latestEnd)
	if err != nil {
		t.Fatalf("testfixtures: failed to find next available venue slot: %v", err)
	}

	startsAt := nowUTC().Add(minOffset)
	if !latestEnd.Before(startsAt) {
		startsAt = latestEnd.Add(time.Hour)
	}

	return startsAt
}
