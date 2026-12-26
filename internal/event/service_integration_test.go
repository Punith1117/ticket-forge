package event_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Punith1117/ticket-forge/internal/event"
	"github.com/Punith1117/ticket-forge/internal/idempotency"
	"github.com/Punith1117/ticket-forge/internal/organizer"
	"github.com/Punith1117/ticket-forge/internal/testdb"
	"github.com/Punith1117/ticket-forge/internal/testfixtures"
	"github.com/Punith1117/ticket-forge/internal/venue"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func setupIntegrationDB(t *testing.T) (
	*pgxpool.Pool,
	*event.Service,
) {
	t.Helper()

	pool := testdb.New(t)
	testfixtures.SeedVenues(t, context.Background(), pool)

	service, err := event.NewService(pool)
	if err != nil {
		t.Fatalf("failed to initialize event service: %v", err)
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

func createTestEvent(
	t *testing.T,
	ctx context.Context,
	pool *pgxpool.Pool,
	service *event.Service,
	userID string,
	organizerID string,
) string {
	t.Helper()

	venueID, _ := getActiveVenue(t, ctx, pool)
	bookingID := createTestVenueBooking(
		t,
		ctx,
		pool,
		organizerID,
		venueID,
	)

	response, err := service.Create(
		ctx,
		userID,
		organizerID,
		uuid.NewString(),
		newCreateEventRequest(bookingID),
	)
	if err != nil {
		t.Fatalf("failed to create test event: %v", err)
	}

	return response.Event.ID
}

func getActiveVenue(
	t *testing.T,
	ctx context.Context,
	pool *pgxpool.Pool,
) (venueID string, capacity int32) {
	t.Helper()

	v := testfixtures.GetActiveVenue(t, ctx, pool)
	return v.ID, v.Capacity
}

func createTestVenueBooking(
	t *testing.T,
	ctx context.Context,
	pool *pgxpool.Pool,
	organizerID string,
	venueID string,
) string {
	t.Helper()

	return testfixtures.NewVenueBooking(pool).
		WithOrganizerID(organizerID).
		WithVenueID(venueID).
		Create(t, ctx).ID
}

func newCreateEventRequest(bookingID string) event.CreateEventRequest {
	return event.CreateEventRequest{
		VenueBookingID: bookingID,
		Title:          "Go Conference",
		Description:    "A conference for Go developers",
		TicketCategories: []event.CreateTicketCategoryRequest{
			{
				Name:       "Prime",
				PriceMinor: 50000,
				Capacity:   100,
			},
			{
				Name:       "Basic",
				PriceMinor: 20000,
				Capacity:   150,
			},
		},
	}
}

func TestCreate_Success(t *testing.T) {
	t.Parallel()

	pool, service := setupIntegrationDB(t)
	ctx := context.Background()

	userID, organizerID := createTestUserAndOrganizer(t, ctx, pool)
	venueID, venueCapacity := getActiveVenue(t, ctx, pool)
	bookingID := createTestVenueBooking(t, ctx, pool, organizerID, venueID)

	req := newCreateEventRequest(bookingID)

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

	if response.Event.ID == "" {
		t.Fatal("expected an event ID")
	}

	if response.Event.OrganizerProfileID != organizerID {
		t.Errorf(
			"expected organizer ID %s, got %s",
			organizerID,
			response.Event.OrganizerProfileID,
		)
	}

	if response.Event.VenueBookingID != bookingID {
		t.Errorf(
			"expected booking ID %s, got %s",
			bookingID,
			response.Event.VenueBookingID,
		)
	}

	if response.Event.Status != "active" {
		t.Errorf("expected active status, got %s", response.Event.Status)
	}

	if response.Event.BookingStatus != "open" {
		t.Errorf(
			"expected open booking status, got %s",
			response.Event.BookingStatus,
		)
	}

	if len(response.TicketCategories) != 2 {
		t.Fatalf(
			"expected 2 ticket categories, got %d",
			len(response.TicketCategories),
		)
	}

	var totalCapacity int64

	for _, category := range response.TicketCategories {
		totalCapacity += int64(category.Capacity)

		if category.EventID != response.Event.ID {
			t.Errorf(
				"expected category event ID %s, got %s",
				response.Event.ID,
				category.EventID,
			)
		}

		if category.Currency != "INR" {
			t.Errorf("expected INR currency, got %s", category.Currency)
		}
	}

	if totalCapacity > int64(venueCapacity) {
		t.Errorf(
			"ticket capacity %d exceeds venue capacity %d",
			totalCapacity,
			venueCapacity,
		)
	}

	var eventCount int
	var categoryCount int

	err = pool.QueryRow(ctx, `
		SELECT count(*)
		FROM events
		WHERE id = $1
	`, response.Event.ID).Scan(&eventCount)
	if err != nil {
		t.Fatalf("failed to count events: %v", err)
	}

	err = pool.QueryRow(ctx, `
		SELECT count(*)
		FROM ticket_categories
		WHERE event_id = $1
	`, response.Event.ID).Scan(&categoryCount)
	if err != nil {
		t.Fatalf("failed to count ticket categories: %v", err)
	}

	if eventCount != 1 || categoryCount != 2 {
		t.Fatalf(
			"expected 1 event and 2 categories, got %d events and %d categories",
			eventCount,
			categoryCount,
		)
	}
}

func TestCreate_IdempotencyReplay(t *testing.T) {
	t.Parallel()

	pool, service := setupIntegrationDB(t)
	ctx := context.Background()

	userID, organizerID := createTestUserAndOrganizer(t, ctx, pool)
	venueID, _ := getActiveVenue(t, ctx, pool)
	bookingID := createTestVenueBooking(t, ctx, pool, organizerID, venueID)

	req := newCreateEventRequest(bookingID)
	key := uuid.NewString()

	first, err := service.Create(ctx, userID, organizerID, key, req)
	if err != nil {
		t.Fatalf("first Create failed: %v", err)
	}

	second, err := service.Create(ctx, userID, organizerID, key, req)
	if err != nil {
		t.Fatalf("second Create failed: %v", err)
	}

	if first.Event.ID != second.Event.ID {
		t.Fatalf(
			"expected replayed event ID %s, got %s",
			first.Event.ID,
			second.Event.ID,
		)
	}

	if len(first.TicketCategories) != len(second.TicketCategories) {
		t.Fatalf(
			"expected %d replayed categories, got %d",
			len(first.TicketCategories),
			len(second.TicketCategories),
		)
	}

	var eventCount int
	var categoryCount int

	err = pool.QueryRow(ctx, `
		SELECT count(*)
		FROM events
		WHERE venue_booking_id = $1
	`, bookingID).Scan(&eventCount)
	if err != nil {
		t.Fatalf("failed to count events: %v", err)
	}

	err = pool.QueryRow(ctx, `
		SELECT count(*)
		FROM ticket_categories
		WHERE event_id = $1
	`, first.Event.ID).Scan(&categoryCount)
	if err != nil {
		t.Fatalf("failed to count categories: %v", err)
	}

	if eventCount != 1 || categoryCount != 2 {
		t.Fatalf(
			"expected 1 event and 2 categories, got %d events and %d categories",
			eventCount,
			categoryCount,
		)
	}
}

func TestCreate_IdempotencyKeyReuse(t *testing.T) {
	t.Parallel()

	pool, service := setupIntegrationDB(t)
	ctx := context.Background()

	userID, organizerID := createTestUserAndOrganizer(t, ctx, pool)
	venueID, _ := getActiveVenue(t, ctx, pool)
	bookingID := createTestVenueBooking(t, ctx, pool, organizerID, venueID)

	req := newCreateEventRequest(bookingID)
	key := uuid.NewString()

	_, err := service.Create(ctx, userID, organizerID, key, req)
	if err != nil {
		t.Fatalf("first Create failed: %v", err)
	}

	req.Title = "Different Go Conference"

	_, err = service.Create(ctx, userID, organizerID, key, req)

	if !errors.Is(err, idempotency.ErrKeyReused) {
		t.Fatalf("expected ErrKeyReused, got %v", err)
	}
}

func TestCreate_RejectsTicketCapacityExceedingVenueCapacity(t *testing.T) {
	t.Parallel()

	pool, service := setupIntegrationDB(t)
	ctx := context.Background()

	userID, organizerID := createTestUserAndOrganizer(t, ctx, pool)
	venueID, venueCapacity := getActiveVenue(t, ctx, pool)
	bookingID := createTestVenueBooking(t, ctx, pool, organizerID, venueID)

	req := newCreateEventRequest(bookingID)
	req.TicketCategories = []event.CreateTicketCategoryRequest{
		{
			Name:       "Prime",
			PriceMinor: 50000,
			Capacity:   venueCapacity + 1,
		},
	}

	_, err := service.Create(
		ctx,
		userID,
		organizerID,
		uuid.NewString(),
		req,
	)

	if !errors.Is(err, event.ErrTicketCapacityExceeded) {
		t.Fatalf("expected ErrTicketCapacityExceeded, got %v", err)
	}

	var count int

	err = pool.QueryRow(ctx, `
		SELECT count(*)
		FROM events
		WHERE venue_booking_id = $1
	`, bookingID).Scan(&count)
	if err != nil {
		t.Fatalf("failed to count events: %v", err)
	}

	if count != 0 {
		t.Fatalf("expected no event to be created, got %d", count)
	}
}

func TestCreate_RejectsCancelledVenueBooking(t *testing.T) {
	t.Parallel()

	pool, service := setupIntegrationDB(t)
	ctx := context.Background()

	userID, organizerID := createTestUserAndOrganizer(t, ctx, pool)
	venueID, _ := getActiveVenue(t, ctx, pool)
	bookingID := createTestVenueBooking(t, ctx, pool, organizerID, venueID)

	_, err := pool.Exec(ctx, `
		UPDATE venue_bookings
		SET status = 'cancelled'
		WHERE id = $1
	`, bookingID)
	if err != nil {
		t.Fatalf("failed to cancel test booking: %v", err)
	}

	_, err = service.Create(
		ctx,
		userID,
		organizerID,
		uuid.NewString(),
		newCreateEventRequest(bookingID),
	)

	if !errors.Is(err, event.ErrVenueBookingUnavailable) {
		t.Fatalf("expected ErrVenueBookingUnavailable, got %v", err)
	}
}

func TestCreate_RejectsBookingOwnedByAnotherOrganizer(t *testing.T) {
	t.Parallel()

	pool, service := setupIntegrationDB(t)
	ctx := context.Background()

	_, bookingOwnerID := createTestUserAndOrganizer(t, ctx, pool)
	otherUserID, otherOrganizerID := createTestUserAndOrganizer(t, ctx, pool)

	venueID, _ := getActiveVenue(t, ctx, pool)
	bookingID := createTestVenueBooking(t, ctx, pool, bookingOwnerID, venueID)

	_, err := service.Create(
		ctx,
		otherUserID,
		otherOrganizerID,
		uuid.NewString(),
		newCreateEventRequest(bookingID),
	)

	if !errors.Is(err, event.ErrVenueBookingNotFound) {
		t.Fatalf("expected ErrVenueBookingNotFound, got %v", err)
	}
}

func TestCreate_AllowsBookingWhenVenueIsDeactivated(t *testing.T) {
	t.Parallel()

	pool, service := setupIntegrationDB(t)
	ctx := context.Background()

	userID, organizerID := createTestUserAndOrganizer(t, ctx, pool)
	venueID, _ := getActiveVenue(t, ctx, pool)
	bookingID := createTestVenueBooking(t, ctx, pool, organizerID, venueID)

	// Restore the venue after this test so other tests can use it.
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `
			UPDATE venues
			SET is_active = true
			WHERE id = $1
		`, venueID)
	})

	_, err := pool.Exec(ctx, `
		UPDATE venues
		SET is_active = false
		WHERE id = $1
	`, venueID)
	if err != nil {
		t.Fatalf("failed to deactivate venue: %v", err)
	}

	_, err = service.Create(
		ctx,
		userID,
		organizerID,
		uuid.NewString(),
		newCreateEventRequest(bookingID),
	)
	if err != nil {
		t.Fatalf("expected event creation to work for existing booking: %v", err)
	}
}

func TestCreate_RejectsSecondActiveEventForBooking(t *testing.T) {
	t.Parallel()

	pool, service := setupIntegrationDB(t)
	ctx := context.Background()

	userID, organizerID := createTestUserAndOrganizer(t, ctx, pool)
	venueID, _ := getActiveVenue(t, ctx, pool)
	bookingID := createTestVenueBooking(t, ctx, pool, organizerID, venueID)

	req := newCreateEventRequest(bookingID)

	_, err := service.Create(
		ctx,
		userID,
		organizerID,
		uuid.NewString(),
		req,
	)
	if err != nil {
		t.Fatalf("first Create failed: %v", err)
	}

	_, err = service.Create(
		ctx,
		userID,
		organizerID,
		uuid.NewString(),
		req,
	)

	if !errors.Is(err, event.ErrActiveEventAlreadyExists) {
		t.Fatalf("expected ErrActiveEventAlreadyExists, got %v", err)
	}

	var count int

	err = pool.QueryRow(ctx, `
		SELECT count(*)
		FROM events
		WHERE venue_booking_id = $1
		  AND status = 'active'
	`, bookingID).Scan(&count)
	if err != nil {
		t.Fatalf("failed to count active events: %v", err)
	}

	if count != 1 {
		t.Fatalf("expected exactly 1 active event, got %d", count)
	}
}

func TestCreate_ConcurrentCreationForSameBooking(t *testing.T) {
	t.Parallel()

	pool, service := setupIntegrationDB(t)
	ctx := context.Background()

	userID, organizerID := createTestUserAndOrganizer(t, ctx, pool)
	venueID, _ := getActiveVenue(t, ctx, pool)
	bookingID := createTestVenueBooking(t, ctx, pool, organizerID, venueID)

	const attempts = 2

	var wg sync.WaitGroup
	errs := make(chan error, attempts)

	start := make(chan struct{})

	for i := 0; i < attempts; i++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			<-start

			_, err := service.Create(
				ctx,
				userID,
				organizerID,
				uuid.NewString(),
				newCreateEventRequest(bookingID),
			)

			errs <- err
		}()
	}

	close(start)
	wg.Wait()
	close(errs)

	var successCount int
	var conflictCount int

	for err := range errs {
		switch {
		case err == nil:
			successCount++

		case errors.Is(err, event.ErrActiveEventAlreadyExists):
			conflictCount++

		default:
			t.Fatalf("unexpected concurrent creation error: %v", err)
		}
	}

	if successCount != 1 {
		t.Errorf("expected 1 successful creation, got %d", successCount)
	}

	if conflictCount != 1 {
		t.Errorf("expected 1 active-event conflict, got %d", conflictCount)
	}

	var count int

	err := pool.QueryRow(ctx, `
		SELECT count(*)
		FROM events
		WHERE venue_booking_id = $1
		  AND status = 'active'
	`, bookingID).Scan(&count)
	if err != nil {
		t.Fatalf("failed to count active events: %v", err)
	}

	if count != 1 {
		t.Fatalf("expected exactly 1 active event in database, got %d", count)
	}
}

func TestUpdateBookingStatus_PauseEvent(t *testing.T) {
	t.Parallel()

	pool, service := setupIntegrationDB(t)
	ctx := context.Background()

	userID, organizerID := createTestUserAndOrganizer(t, ctx, pool)

	eventID := createTestEvent(
		t,
		ctx,
		pool,
		service,
		userID,
		organizerID,
	)

	response, err := service.UpdateBookingStatus(
		ctx,
		organizerID,
		eventID,
		event.UpdateBookingStatusRequest{
			BookingStatus: "paused",
		},
	)
	if err != nil {
		t.Fatalf("UpdateBookingStatus failed: %v", err)
	}

	if response.Event.BookingStatus != "paused" {
		t.Errorf(
			"expected booking status paused, got %s",
			response.Event.BookingStatus,
		)
	}

	if response.Event.Status != "active" {
		t.Errorf(
			"expected event status active, got %s",
			response.Event.Status,
		)
	}

	var bookingStatus string
	err = pool.QueryRow(ctx, `
		SELECT booking_status
		FROM events
		WHERE id = $1
	`, eventID).Scan(&bookingStatus)
	if err != nil {
		t.Fatalf("failed to retrieve event booking status: %v", err)
	}

	if bookingStatus != "paused" {
		t.Errorf("expected database status paused, got %s", bookingStatus)
	}
}

func TestUpdateBookingStatus_ReopenEvent(t *testing.T) {
	t.Parallel()

	pool, service := setupIntegrationDB(t)
	ctx := context.Background()

	userID, organizerID := createTestUserAndOrganizer(t, ctx, pool)

	eventID := createTestEvent(
		t,
		ctx,
		pool,
		service,
		userID,
		organizerID,
	)

	_, err := service.UpdateBookingStatus(
		ctx,
		organizerID,
		eventID,
		event.UpdateBookingStatusRequest{
			BookingStatus: "paused",
		},
	)
	if err != nil {
		t.Fatalf("failed to pause event: %v", err)
	}

	response, err := service.UpdateBookingStatus(
		ctx,
		organizerID,
		eventID,
		event.UpdateBookingStatusRequest{
			BookingStatus: "open",
		},
	)
	if err != nil {
		t.Fatalf("failed to reopen event: %v", err)
	}

	if response.Event.BookingStatus != "open" {
		t.Errorf(
			"expected booking status open, got %s",
			response.Event.BookingStatus,
		)
	}
}

func TestUpdateBookingStatus_RejectsAnotherOrganizer(t *testing.T) {
	t.Parallel()

	pool, service := setupIntegrationDB(t)
	ctx := context.Background()

	userID, organizerID := createTestUserAndOrganizer(t, ctx, pool)
	_, anotherOrganizerID := createTestUserAndOrganizer(t, ctx, pool)

	eventID := createTestEvent(
		t,
		ctx,
		pool,
		service,
		userID,
		organizerID,
	)

	_, err := service.UpdateBookingStatus(
		ctx,
		anotherOrganizerID,
		eventID,
		event.UpdateBookingStatusRequest{
			BookingStatus: "paused",
		},
	)

	if !errors.Is(err, event.ErrEventNotFound) {
		t.Fatalf("expected ErrEventNotFound, got %v", err)
	}

	var bookingStatus string
	err = pool.QueryRow(ctx, `
		SELECT booking_status
		FROM events
		WHERE id = $1
	`, eventID).Scan(&bookingStatus)
	if err != nil {
		t.Fatalf("failed to retrieve event: %v", err)
	}

	if bookingStatus != "open" {
		t.Errorf(
			"expected booking status to remain open, got %s",
			bookingStatus,
		)
	}
}

func TestUpdateBookingStatus_RejectsCancelledEvent(t *testing.T) {
	t.Parallel()

	pool, service := setupIntegrationDB(t)
	ctx := context.Background()

	userID, organizerID := createTestUserAndOrganizer(t, ctx, pool)

	eventID := createTestEvent(
		t,
		ctx,
		pool,
		service,
		userID,
		organizerID,
	)

	_, err := pool.Exec(ctx, `
		UPDATE events
		SET status = 'cancelled'
		WHERE id = $1
	`, eventID)
	if err != nil {
		t.Fatalf("failed to cancel test event: %v", err)
	}

	_, err = service.UpdateBookingStatus(
		ctx,
		organizerID,
		eventID,
		event.UpdateBookingStatusRequest{
			BookingStatus: "open",
		},
	)

	if !errors.Is(err, event.ErrEventNotActive) {
		t.Fatalf("expected ErrEventNotActive, got %v", err)
	}
}

func TestUpdateBookingStatus_RejectsInvalidStatus(t *testing.T) {
	t.Parallel()

	pool, service := setupIntegrationDB(t)
	ctx := context.Background()

	_, organizerID := createTestUserAndOrganizer(t, ctx, pool)

	_, err := service.UpdateBookingStatus(
		ctx,
		organizerID,
		uuid.NewString(),
		event.UpdateBookingStatusRequest{
			BookingStatus: "closed",
		},
	)

	if !errors.Is(err, event.ErrInvalidBookingStatus) {
		t.Fatalf("expected ErrInvalidBookingStatus, got %v", err)
	}
}

func TestUpdateBookingStatus_SameStatusSucceeds(t *testing.T) {
	t.Parallel()

	pool, service := setupIntegrationDB(t)
	ctx := context.Background()

	userID, organizerID := createTestUserAndOrganizer(t, ctx, pool)

	eventID := createTestEvent(
		t,
		ctx,
		pool,
		service,
		userID,
		organizerID,
	)

	response, err := service.UpdateBookingStatus(
		ctx,
		organizerID,
		eventID,
		event.UpdateBookingStatusRequest{
			BookingStatus: "open",
		},
	)
	if err != nil {
		t.Fatalf("updating to the existing status failed: %v", err)
	}

	if response.Event.BookingStatus != "open" {
		t.Errorf(
			"expected booking status open, got %s",
			response.Event.BookingStatus,
		)
	}
}

func TestPublicEventListings_ExcludeCompletedEvents(t *testing.T) {
	t.Parallel()

	pool, eventService := setupIntegrationDB(t)
	ctx := context.Background()

	venueService, err := venue.NewService(pool)
	if err != nil {
		t.Fatalf("failed to initialize venue service: %v", err)
	}
	organizerService, err := organizer.NewService(pool)
	if err != nil {
		t.Fatalf("failed to initialize organizer service: %v", err)
	}

	userID, organizerID := createTestUserAndOrganizer(t, ctx, pool)
	venueID, _ := getActiveVenue(t, ctx, pool)

	now := time.Now().UTC().Truncate(time.Second)

	createScheduledEvent := func(title string, start, end time.Time) string {
		vb := testfixtures.NewVenueBooking(pool).
			WithOrganizerID(organizerID).
			WithVenueID(venueID).
			WithStartsAt(start).
			WithEndsAt(end).
			Create(t, ctx)

		req := newCreateEventRequest(vb.ID)
		req.Title = title
		resp, err := eventService.Create(ctx, userID, organizerID, uuid.NewString(), req)
		if err != nil {
			t.Fatalf("failed to create event %q: %v", title, err)
		}
		return resp.Event.ID
	}

	// Create all bookings in the future first (so Create succeeds), then move past/ongoing windows.
	completedID := createScheduledEvent("Completed Event", now.Add(48*time.Hour), now.Add(50*time.Hour))
	ongoingID := createScheduledEvent("Ongoing Event", now.Add(72*time.Hour), now.Add(74*time.Hour))
	futureID := createScheduledEvent("Future Event", now.Add(96*time.Hour), now.Add(98*time.Hour))

	if _, err := pool.Exec(ctx, `
		UPDATE venue_bookings vb
		SET starts_at = $2, ends_at = $3
		FROM events e
		WHERE e.id = $1 AND vb.id = e.venue_booking_id
	`, completedID, now.Add(-4*time.Hour), now.Add(-3*time.Hour)); err != nil {
		t.Fatalf("failed to move completed event to the past: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		UPDATE venue_bookings vb
		SET starts_at = $2, ends_at = $3
		FROM events e
		WHERE e.id = $1 AND vb.id = e.venue_booking_id
	`, ongoingID, now.Add(-1*time.Hour), now.Add(1*time.Hour)); err != nil {
		t.Fatalf("failed to move ongoing event window: %v", err)
	}

	// 1. ListPublicEvents excludes completed, includes ongoing + future.
	publicResp, err := eventService.ListPublicEvents(ctx, event.PublicEventsFilter{})
	if err != nil {
		t.Fatalf("ListPublicEvents failed: %v", err)
	}
	gotPublic := make(map[string]bool, len(publicResp.Events))
	for _, e := range publicResp.Events {
		gotPublic[e.ID] = true
	}
	if gotPublic[completedID] {
		t.Errorf("ListPublicEvents returned completed event %s", completedID)
	}
	if !gotPublic[ongoingID] || !gotPublic[futureID] {
		t.Errorf("ListPublicEvents missing ongoing or future event: got=%v", gotPublic)
	}

	// 2. ListVenueEvents excludes completed, includes ongoing + future.
	venueResp, err := venueService.ListVenueEvents(ctx, venueID)
	if err != nil {
		t.Fatalf("ListVenueEvents failed: %v", err)
	}
	gotVenue := make(map[string]bool, len(venueResp.Events))
	for _, e := range venueResp.Events {
		gotVenue[e.ID] = true
	}
	if gotVenue[completedID] {
		t.Errorf("ListVenueEvents returned completed event %s", completedID)
	}
	if !gotVenue[ongoingID] || !gotVenue[futureID] {
		t.Errorf("ListVenueEvents missing ongoing or future event: got=%v", gotVenue)
	}

	// 3. ListPublicOrganizerEvents excludes completed, includes ongoing + future.
	orgRows, err := organizerService.ListPublicOrganizerEvents(ctx, organizerID)
	if err != nil {
		t.Fatalf("ListPublicOrganizerEvents failed: %v", err)
	}
	gotOrg := make(map[string]bool, len(orgRows))
	for _, e := range orgRows {
		gotOrg[uuid.UUID(e.ID.Bytes).String()] = true
	}
	if gotOrg[completedID] {
		t.Errorf("ListPublicOrganizerEvents returned completed event %s", completedID)
	}
	if !gotOrg[ongoingID] || !gotOrg[futureID] {
		t.Errorf("ListPublicOrganizerEvents missing ongoing or future event: got=%v", gotOrg)
	}

	// 4. Direct public detail stays readable (200 OK).
	if _, err := eventService.GetPublicEvent(ctx, completedID); err != nil {
		t.Errorf("expected GetPublicEvent to return completed event, got %v", err)
	}

	// 5. Availability reports ended & not bookable for completed event.
	avail, err := eventService.GetEventAvailability(ctx, completedID)
	if err != nil {
		t.Fatalf("GetEventAvailability failed: %v", err)
	}
	if avail.EffectiveAvailability != "ended" || avail.IsBookable {
		t.Errorf("expected ended/not-bookable availability, got %+v", avail)
	}

	// 6. Organizer history still includes completed event.
	myEvents, err := eventService.ListOrganizerEvents(ctx, organizerID)
	if err != nil {
		t.Fatalf("ListOrganizerEvents failed: %v", err)
	}
	foundInHistory := false
	for _, e := range myEvents.Events {
		if e.ID == completedID {
			foundInHistory = true
			break
		}
	}
	if !foundInHistory {
		t.Errorf("expected ListOrganizerEvents to still include completed event %s", completedID)
	}
}

func TestCreate_RejectsEndedVenueBooking(t *testing.T) {
	t.Parallel()

	pool, service := setupIntegrationDB(t)
	ctx := context.Background()

	userID, organizerID := createTestUserAndOrganizer(t, ctx, pool)
	venueID, _ := getActiveVenue(t, ctx, pool)
	vbID := createTestVenueBooking(t, ctx, pool, organizerID, venueID)

	now := time.Now().UTC()
	if _, err := pool.Exec(ctx, `
		UPDATE venue_bookings
		SET starts_at = $2, ends_at = $3
		WHERE id = $1
	`, vbID, now.Add(-2*time.Hour), now.Add(-1*time.Hour)); err != nil {
		t.Fatalf("failed to move venue booking to the past: %v", err)
	}

	_, err := service.Create(ctx, userID, organizerID, uuid.NewString(), newCreateEventRequest(vbID))
	if !errors.Is(err, event.ErrVenueBookingUnavailable) {
		t.Fatalf("expected ErrVenueBookingUnavailable, got %v", err)
	}
}

func TestUpdateBookingStatus_RejectsEndedEvent(t *testing.T) {
	t.Parallel()

	pool, service := setupIntegrationDB(t)
	ctx := context.Background()

	userID, organizerID := createTestUserAndOrganizer(t, ctx, pool)
	eventID := createTestEvent(t, ctx, pool, service, userID, organizerID)

	now := time.Now().UTC()
	if _, err := pool.Exec(ctx, `
		UPDATE venue_bookings vb
		SET starts_at = $2, ends_at = $3
		FROM events e
		WHERE e.id = $1 AND vb.id = e.venue_booking_id
	`, eventID, now.Add(-2*time.Hour), now.Add(-1*time.Hour)); err != nil {
		t.Fatalf("failed to move event to the past: %v", err)
	}

	_, err := service.UpdateBookingStatus(ctx, organizerID, eventID, event.UpdateBookingStatusRequest{
		BookingStatus: "paused",
	})
	if !errors.Is(err, event.ErrEventEnded) {
		t.Fatalf("expected ErrEventEnded, got %v", err)
	}
}

func TestCancel_RejectsEndedEvent(t *testing.T) {
	t.Parallel()

	pool, service := setupIntegrationDB(t)
	ctx := context.Background()

	userID, organizerID := createTestUserAndOrganizer(t, ctx, pool)
	eventID := createTestEvent(t, ctx, pool, service, userID, organizerID)

	now := time.Now().UTC()
	if _, err := pool.Exec(ctx, `
		UPDATE venue_bookings vb
		SET starts_at = $2, ends_at = $3
		FROM events e
		WHERE e.id = $1 AND vb.id = e.venue_booking_id
	`, eventID, now.Add(-2*time.Hour), now.Add(-1*time.Hour)); err != nil {
		t.Fatalf("failed to move event to the past: %v", err)
	}

	_, err := service.Cancel(ctx, userID, organizerID, eventID, uuid.NewString(), event.CancelEventRequest{
		Reason: "too late",
	})
	if !errors.Is(err, event.ErrEventEnded) {
		t.Fatalf("expected ErrEventEnded, got %v", err)
	}
}
