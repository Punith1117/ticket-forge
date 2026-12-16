package booking_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Punith1117/ticket-forge/internal/booking"
	"github.com/Punith1117/ticket-forge/internal/event"
	"github.com/Punith1117/ticket-forge/internal/testdb"
	"github.com/Punith1117/ticket-forge/internal/testfixtures"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type bookingTestFixture struct {
	pool       *pgxpool.Pool
	service    *booking.Service
	customerID string
	eventID    string
	categoryID string
}

func setupBookingIntegrationDB(t *testing.T) *bookingTestFixture {
	t.Helper()

	ctx := context.Background()
	pool := testdb.New(t)
	testfixtures.SeedVenues(t, ctx, pool)

	customerID := testfixtures.NewUser(pool).WithDisplayName("Booking Test User").Create(t, ctx).ID
	organizerID := testfixtures.NewOrganizer(pool).
		WithUserID(customerID).
		WithDisplayName("Booking Test Organizer").
		Create(t, ctx).ID

	venue := testfixtures.GetActiveVenue(t, ctx, pool)
	venueBookingID := testfixtures.NewVenueBooking(pool).
		WithOrganizerID(organizerID).
		WithVenueID(venue.ID).
		Create(t, ctx).ID

	eventService, err := event.NewService(pool)
	if err != nil {
		t.Fatalf("failed to initialize event service: %v", err)
	}

	eventResponse, err := eventService.Create(
		ctx,
		customerID,
		organizerID,
		uuid.NewString(),
		event.CreateEventRequest{
			VenueBookingID: venueBookingID,
			Title:          "Booking Integration Test",
			Description:    "Test event for reservation lifecycle",
			TicketCategories: []event.CreateTicketCategoryRequest{
				{
					Name:       "General",
					PriceMinor: 50000,
					Capacity:   min(10, venue.Capacity),
				},
			},
		},
	)
	if err != nil {
		t.Fatalf("failed to create test event: %v", err)
	}

	categoryID := eventResponse.TicketCategories[0].ID

	bookingService, err := booking.NewService(pool)
	if err != nil {
		t.Fatalf("failed to initialize booking service: %v", err)
	}

	return &bookingTestFixture{
		pool:       pool,
		service:    bookingService,
		customerID: customerID,
		eventID:    eventResponse.Event.ID,
		categoryID: categoryID,
	}
}

func (f *bookingTestFixture) createReservation(
	t *testing.T,
	quantity int32,
) booking.CreateReservationResponse {
	t.Helper()

	response, err := f.service.CreateReservation(
		context.Background(),
		f.customerID,
		f.eventID,
		booking.CreateReservationRequest{
			TicketCategoryID: f.categoryID,
			Quantity:         quantity,
		},
		uuid.NewString(),
	)
	if err != nil {
		t.Fatalf("failed to create reservation: %v", err)
	}

	return response
}

func TestCreateReservation_LazyExpirationReleasesInventory(t *testing.T) {
	t.Parallel()

	f := setupBookingIntegrationDB(t)
	ctx := context.Background()

	// First customer request reserves 2 tickets.
	first := f.createReservation(t, 2)

	if first.Status != "held" {
		t.Fatalf("expected held status, got %s", first.Status)
	}

	// Simulate the passage of five minutes without sleeping.
	_, err := f.pool.Exec(ctx, `
		UPDATE reservations
		SET expires_at = clock_timestamp() - interval '1 second'
		WHERE id = $1
	`, first.ID)
	if err != nil {
		t.Fatalf("failed to expire test reservation: %v", err)
	}

	// A new request for the same category should reclaim the expired hold.
	second := f.createReservation(t, 3)

	if second.Status != "held" {
		t.Fatalf("expected second reservation to be held, got %s", second.Status)
	}

	// Verify the old reservation was actually expired.
	var firstStatus string

	err = f.pool.QueryRow(ctx, `
		SELECT status
		FROM reservations
		WHERE id = $1
	`, first.ID).Scan(&firstStatus)
	if err != nil {
		t.Fatalf("failed to retrieve first reservation: %v", err)
	}

	if firstStatus != "expired" {
		t.Fatalf(
			"expected first reservation status expired, got %s",
			firstStatus,
		)
	}

	// The old quantity (2) must have been released.
	// Only the new reservation quantity (3) should remain reserved.
	var reservedQuantity int32
	var soldQuantity int32

	err = f.pool.QueryRow(ctx, `
		SELECT reserved_quantity, sold_quantity
		FROM inventory
		WHERE ticket_category_id = $1
	`, f.categoryID).Scan(&reservedQuantity, &soldQuantity)
	if err != nil {
		t.Fatalf("failed to retrieve inventory: %v", err)
	}

	if reservedQuantity != 3 {
		t.Errorf(
			"expected reserved quantity 3, got %d",
			reservedQuantity,
		)
	}

	if soldQuantity != 0 {
		t.Errorf(
			"expected sold quantity 0, got %d",
			soldQuantity,
		)
	}
}

func TestCreateReservation_DoesNotExpireActiveReservations(t *testing.T) {
	t.Parallel()

	f := setupBookingIntegrationDB(t)
	ctx := context.Background()

	first := f.createReservation(t, 2)
	second := f.createReservation(t, 3)

	var firstStatus string
	var secondStatus string

	err := f.pool.QueryRow(ctx, `
		SELECT status
		FROM reservations
		WHERE id = $1
	`, first.ID).Scan(&firstStatus)
	if err != nil {
		t.Fatalf("failed to retrieve first reservation: %v", err)
	}

	err = f.pool.QueryRow(ctx, `
		SELECT status
		FROM reservations
		WHERE id = $1
	`, second.ID).Scan(&secondStatus)
	if err != nil {
		t.Fatalf("failed to retrieve second reservation: %v", err)
	}

	if firstStatus != "held" || secondStatus != "held" {
		t.Fatalf(
			"expected both reservations to remain held; got %s and %s",
			firstStatus,
			secondStatus,
		)
	}

	var reservedQuantity int32

	err = f.pool.QueryRow(ctx, `
		SELECT reserved_quantity
		FROM inventory
		WHERE ticket_category_id = $1
	`, f.categoryID).Scan(&reservedQuantity)
	if err != nil {
		t.Fatalf("failed to retrieve inventory: %v", err)
	}

	if reservedQuantity != 5 {
		t.Errorf("expected reserved quantity 5, got %d", reservedQuantity)
	}
}

func TestCreateReservation_InsufficientInventory(t *testing.T) {
	t.Parallel()

	f := setupBookingIntegrationDB(t)

	// The test category has a capacity of at most 10.
	_, err := f.service.CreateReservation(
		context.Background(),
		f.customerID,
		f.eventID,
		booking.CreateReservationRequest{
			TicketCategoryID: f.categoryID,
			Quantity:         11,
		},
		uuid.NewString(),
	)

	if !errors.Is(err, booking.ErrInsufficientInventory) {
		t.Fatalf(
			"expected ErrInsufficientInventory, got %v",
			err,
		)
	}
}

func TestGetReservationStatus_LifecycleStates(t *testing.T) {
	t.Parallel()

	f := setupBookingIntegrationDB(t)
	ctx := context.Background()

	createHeld := func(qty int32) booking.CreateReservationResponse {
		t.Helper()
		res, err := f.service.CreateReservation(
			ctx,
			f.customerID,
			f.eventID,
			booking.CreateReservationRequest{
				TicketCategoryID: f.categoryID,
				Quantity:         qty,
			},
			uuid.NewString(),
		)
		if err != nil {
			t.Fatalf("failed to create reservation: %v", err)
		}
		return res
	}

	// 1. Held & unpaid -> PENDING, non-terminal, payment nil
	res := createHeld(1)
	status, err := f.service.GetReservationStatus(ctx, f.customerID, res.ID)
	if err != nil {
		t.Fatalf("GetReservationStatus(held unpaid) failed: %v", err)
	}
	if status.Outcome != booking.OutcomePending || status.IsTerminal {
		t.Fatalf("expected PENDING/non-terminal, got %s/%v", status.Outcome, status.IsTerminal)
	}
	if status.Reservation.Status != "held" || status.Payment != nil || status.Booking != nil || status.Refund != nil {
		t.Fatalf("unexpected sub-objects for held unpaid: %+v", status)
	}

	// 2. Ownership isolation -> ErrReservationNotFound for another customer
	otherCustomerID := uuid.NewString()
	if _, err := f.service.GetReservationStatus(ctx, otherCustomerID, res.ID); !errors.Is(err, booking.ErrReservationNotFound) {
		t.Fatalf("expected ErrReservationNotFound for other customer, got %v", err)
	}

	// 3. Held & payment pending -> PENDING, Payment != nil
	attempt1 := testfixtures.NewPaymentAttempt(f.pool).
		WithReservationID(res.ID).
		WithAmountMinor(50000).
		WithStatus("pending").
		WithProviderOrderReference("ord_" + uuid.NewString()).
		Create(t, ctx).ID

	status, err = f.service.GetReservationStatus(ctx, f.customerID, res.ID)
	if err != nil {
		t.Fatalf("GetReservationStatus(held pending) failed: %v", err)
	}
	if status.Outcome != booking.OutcomePending || status.IsTerminal || status.Payment == nil || status.Payment.Status != "pending" {
		t.Fatalf("unexpected status for held pending: %+v", status)
	}

	// 4. Held & payment failed -> PENDING (user can retry)
	_, err = f.pool.Exec(ctx, `
		UPDATE payment_attempts SET status = 'failed', failure_reason = 'declined', completed_at = now()
		WHERE id = $1
	`, attempt1)
	if err != nil {
		t.Fatalf("failed to update payment attempt to failed: %v", err)
	}

	status, err = f.service.GetReservationStatus(ctx, f.customerID, res.ID)
	if err != nil {
		t.Fatalf("GetReservationStatus(held failed) failed: %v", err)
	}
	if status.Outcome != booking.OutcomePending || status.IsTerminal || status.Payment == nil || status.Payment.Status != "failed" {
		t.Fatalf("unexpected status for held failed: %+v", status)
	}

	// 5. Held but expires_at <= clock_timestamp() -> EXPIRED (effective status)
	_, err = f.pool.Exec(ctx, `
		UPDATE reservations SET expires_at = now() - interval '1 minute' WHERE id = $1
	`, res.ID)
	if err != nil {
		t.Fatalf("failed to backdate reservation expires_at: %v", err)
	}

	status, err = f.service.GetReservationStatus(ctx, f.customerID, res.ID)
	if err != nil {
		t.Fatalf("GetReservationStatus(clock expired) failed: %v", err)
	}
	if status.Outcome != booking.OutcomeExpired || !status.IsTerminal || status.Reservation.Status != "expired" {
		t.Fatalf("unexpected status for clock expired: %+v", status)
	}

	// 6. Expired & payment succeeded & refund pending -> REFUND_PENDING -> REFUNDED
	attempt2 := testfixtures.NewPaymentAttempt(f.pool).
		WithReservationID(res.ID).
		WithAmountMinor(50000).
		WithStatus("succeeded").
		WithProviderOrderReference("ord_" + uuid.NewString()).
		WithCompletedNow().
		Create(t, ctx).ID
	refundID := testfixtures.NewRefund(f.pool).
		WithPaymentAttemptID(attempt2).
		WithAmountMinor(50000).
		WithStatus("pending").
		Create(t, ctx).ID

	status, err = f.service.GetReservationStatus(ctx, f.customerID, res.ID)
	if err != nil {
		t.Fatalf("GetReservationStatus(refund pending) failed: %v", err)
	}
	if status.Outcome != booking.OutcomeRefundPending || status.IsTerminal || status.Refund == nil || status.Refund.Status != "pending" {
		t.Fatalf("unexpected status for refund pending: %+v", status)
	}

	_, err = f.pool.Exec(ctx, `
		UPDATE refunds SET status = 'succeeded', completed_at = now() WHERE id = $1
	`, refundID)
	if err != nil {
		t.Fatalf("failed to mark refund succeeded: %v", err)
	}

	status, err = f.service.GetReservationStatus(ctx, f.customerID, res.ID)
	if err != nil {
		t.Fatalf("GetReservationStatus(refunded) failed: %v", err)
	}
	if status.Outcome != booking.OutcomeRefunded || !status.IsTerminal || status.Refund == nil || status.Refund.Status != "succeeded" {
		t.Fatalf("unexpected status for refunded: %+v", status)
	}

	// 7. Confirmed reservation with booking -> CONFIRMED
	res2 := createHeld(1)
	attempt3 := testfixtures.NewPaymentAttempt(f.pool).
		WithReservationID(res2.ID).
		WithAmountMinor(50000).
		WithStatus("succeeded").
		WithProviderOrderReference("ord_" + uuid.NewString()).
		WithCompletedNow().
		Create(t, ctx).ID

	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("failed to begin tx: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	confirmRes, err := f.service.ConfirmReservationPayment(ctx, tx, res2.ID, attempt3)
	if err != nil || confirmRes.Status != booking.ConfirmationStatusConfirmed {
		t.Fatalf("ConfirmReservationPayment failed: res=%+v err=%v", confirmRes, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("failed to commit tx: %v", err)
	}

	status, err = f.service.GetReservationStatus(ctx, f.customerID, res2.ID)
	if err != nil {
		t.Fatalf("GetReservationStatus(confirmed) failed: %v", err)
	}
	if status.Outcome != booking.OutcomeConfirmed || !status.IsTerminal || status.Booking == nil || status.Booking.ID != confirmRes.BookingID {
		t.Fatalf("unexpected status for confirmed: %+v", status)
	}
}
