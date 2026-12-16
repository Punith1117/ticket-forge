package venuebooking_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Punith1117/ticket-forge/internal/idempotency"
	"github.com/Punith1117/ticket-forge/internal/testdb"
	"github.com/Punith1117/ticket-forge/internal/testfixtures"
	"github.com/Punith1117/ticket-forge/internal/venuebooking"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func setupIntegrationDB(t *testing.T) (
	*pgxpool.Pool,
	*venuebooking.Service,
) {
	t.Helper()

	pool := testdb.New(t)
	testfixtures.SeedVenues(t, context.Background(), pool)

	service, err := venuebooking.NewService(pool)
	if err != nil {
		t.Fatalf("failed to initialize venue booking service: %v", err)
	}

	return pool, service
}

func createTestUserAndOrganizer(
	t *testing.T,
	ctx context.Context,
	pool *pgxpool.Pool,
) (userID string, organizerID string) {
	t.Helper()

	org := testfixtures.NewOrganizer(pool).
		WithDisplayName("Test Organizer").
		Create(t, ctx)

	return org.UserID, org.ID
}

func getActiveVenueID(
	t *testing.T,
	ctx context.Context,
	pool *pgxpool.Pool,
) string {
	t.Helper()

	return testfixtures.GetActiveVenue(t, ctx, pool).ID
}

func newCreateRequest(
	t *testing.T,
	ctx context.Context,
	pool *pgxpool.Pool,
	venueID string,
) venuebooking.CreateVenueBookingRequest {
	t.Helper()

	return venuebooking.CreateVenueBookingRequest{
		VenueID:         venueID,
		StartsAt:        testfixtures.NextAvailableSlot(t, ctx, pool, venueID, 48*time.Hour),
		DurationMinutes: 60,
	}
}

func TestCreate_Success(t *testing.T) {
	t.Parallel()

	pool, service := setupIntegrationDB(t)
	ctx := context.Background()

	userID, organizerID := createTestUserAndOrganizer(t, ctx, pool)
	venueID := getActiveVenueID(t, ctx, pool)

	req := newCreateRequest(t, ctx, pool, venueID)

	response, err := service.Create(
		ctx,
		userID,
		organizerID,
		uuid.NewString(),
		req,
	)
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	if response.VenueBooking.ID == "" {
		t.Fatal("expected a venue booking ID")
	}

	if response.VenueBooking.OrganizerProfileID != organizerID {
		t.Errorf(
			"expected organizer ID %s, got %s",
			organizerID,
			response.VenueBooking.OrganizerProfileID,
		)
	}

	if response.VenueBooking.VenueID != venueID {
		t.Errorf(
			"expected venue ID %s, got %s",
			venueID,
			response.VenueBooking.VenueID,
		)
	}

	if response.VenueBooking.Status != "active" {
		t.Errorf(
			"expected status active, got %s",
			response.VenueBooking.Status,
		)
	}

	expectedEnd := response.VenueBooking.StartsAt.Add(
		time.Duration(req.DurationMinutes) * time.Minute,
	)

	if !response.VenueBooking.EndsAt.Equal(expectedEnd) {
		t.Errorf(
			"expected end time %s, got %s",
			expectedEnd,
			response.VenueBooking.EndsAt,
		)
	}
}

func TestCreate_IdempotencyReplay(t *testing.T) {
	t.Parallel()

	pool, service := setupIntegrationDB(t)
	ctx := context.Background()

	userID, organizerID := createTestUserAndOrganizer(t, ctx, pool)
	venueID := getActiveVenueID(t, ctx, pool)

	req := newCreateRequest(t, ctx, pool, venueID)
	key := uuid.NewString()

	first, err := service.Create(ctx, userID, organizerID, key, req)
	if err != nil {
		t.Fatalf("first Create failed: %v", err)
	}

	second, err := service.Create(ctx, userID, organizerID, key, req)
	if err != nil {
		t.Fatalf("second Create failed: %v", err)
	}

	if first.VenueBooking.ID != second.VenueBooking.ID {
		t.Fatalf(
			"expected replayed booking ID %s, got %s",
			first.VenueBooking.ID,
			second.VenueBooking.ID,
		)
	}

	var count int

	err = pool.QueryRow(ctx, `
		SELECT count(*)
		FROM venue_bookings
		WHERE organizer_profile_id = $1
	`, organizerID).Scan(&count)
	if err != nil {
		t.Fatalf("failed to count venue bookings: %v", err)
	}

	if count != 1 {
		t.Errorf("expected exactly 1 booking, got %d", count)
	}
}

func TestCreate_IdempotencyKeyReuse(t *testing.T) {
	t.Parallel()

	pool, service := setupIntegrationDB(t)
	ctx := context.Background()

	userID, organizerID := createTestUserAndOrganizer(t, ctx, pool)
	venueID := getActiveVenueID(t, ctx, pool)

	req := newCreateRequest(t, ctx, pool, venueID)
	key := uuid.NewString()

	_, err := service.Create(ctx, userID, organizerID, key, req)
	if err != nil {
		t.Fatalf("first Create failed: %v", err)
	}

	// Change the request while reusing the original key.
	req.DurationMinutes = 120

	_, err = service.Create(ctx, userID, organizerID, key, req)

	if !errors.Is(err, idempotency.ErrKeyReused) {
		t.Fatalf("expected ErrKeyReused, got %v", err)
	}
}

func TestCreate_RejectsOverlappingBooking(t *testing.T) {
	t.Parallel()

	pool, service := setupIntegrationDB(t)
	ctx := context.Background()

	userID, organizerID := createTestUserAndOrganizer(t, ctx, pool)
	venueID := getActiveVenueID(t, ctx, pool)

	firstReq := newCreateRequest(t, ctx, pool, venueID)

	_, err := service.Create(
		ctx,
		userID,
		organizerID,
		uuid.NewString(),
		firstReq,
	)
	if err != nil {
		t.Fatalf("first Create failed: %v", err)
	}

	secondReq := firstReq
	secondReq.StartsAt = firstReq.StartsAt.Add(30 * time.Minute)

	_, err = service.Create(
		ctx,
		userID,
		organizerID,
		uuid.NewString(),
		secondReq,
	)

	if !errors.Is(err, venuebooking.ErrVenueBookingOverlap) {
		t.Fatalf("expected ErrVenueBookingOverlap, got %v", err)
	}
}
