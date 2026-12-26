package booking_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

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

	return setupBookingIntegrationDBWithCapacity(t, 10)
}

func setupBookingIntegrationDBWithCapacity(t *testing.T, capacity int32) *bookingTestFixture {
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
					Capacity:   min(capacity, venue.Capacity),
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

func (f *bookingTestFixture) queryInventoryState(t *testing.T, ctx context.Context) (capacity, available, reserved, sold int32) {
	t.Helper()

	if err := f.pool.QueryRow(ctx, `
		SELECT tc.capacity, i.reserved_quantity, i.sold_quantity
		FROM ticket_categories tc
		JOIN inventory i ON i.ticket_category_id = tc.id
		WHERE tc.id = $1
	`, f.categoryID).Scan(&capacity, &reserved, &sold); err != nil {
		t.Fatalf("failed to query inventory state: %v", err)
	}

	return capacity, capacity - reserved - sold, reserved, sold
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
		WithProviderOrderReference("ord_"+uuid.NewString()).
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
		WithProviderOrderReference("ord_"+uuid.NewString()).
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
		WithProviderOrderReference("ord_"+uuid.NewString()).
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

func TestCreateReservation_ConcurrentNoOversell(t *testing.T) {
	t.Parallel()

	const (
		capacity      = 5
		totalRequests = 20
	)

	f := setupBookingIntegrationDBWithCapacity(t, capacity)
	ctx := context.Background()

	type result struct {
		resp booking.CreateReservationResponse
		err  error
	}

	results := make([]result, totalRequests)
	start := make(chan struct{})
	var wg sync.WaitGroup

	for i := range totalRequests {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start

			resp, err := f.service.CreateReservation(
				ctx,
				f.customerID,
				f.eventID,
				booking.CreateReservationRequest{
					TicketCategoryID: f.categoryID,
					Quantity:         1,
				},
				uuid.NewString(),
			)
			results[idx] = result{resp: resp, err: err}
		}(i)
	}

	close(start)
	wg.Wait()

	var succeeded, insufficient int
	for i, r := range results {
		switch {
		case r.err == nil:
			if r.resp.Status != "held" || r.resp.Quantity != 1 {
				t.Errorf("request %d: unexpected response %+v", i, r.resp)
			}
			succeeded++
		case errors.Is(r.err, booking.ErrInsufficientInventory):
			insufficient++
		default:
			t.Errorf("request %d: unexpected error: %v", i, r.err)
		}
	}

	if succeeded != capacity {
		t.Fatalf("expected %d succeeded reservations, got %d (insufficient=%d)", capacity, succeeded, insufficient)
	}
	if insufficient != totalRequests-capacity {
		t.Fatalf("expected %d ErrInsufficientInventory errors, got %d", totalRequests-capacity, insufficient)
	}

	_, availableQty, reservedQty, soldQty := f.queryInventoryState(t, ctx)

	if availableQty != 0 || reservedQty != capacity || soldQty != 0 {
		t.Fatalf("unexpected inventory state: available=%d reserved=%d sold=%d", availableQty, reservedQty, soldQty)
	}

	var heldCount int
	if err := f.pool.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM reservations
		WHERE ticket_category_id = $1 AND status = 'held'
	`, f.categoryID).Scan(&heldCount); err != nil {
		t.Fatalf("failed to count held reservations: %v", err)
	}
	if heldCount != capacity {
		t.Fatalf("expected %d held reservations, got %d", capacity, heldCount)
	}
}

func TestBooking_ConcurrentCreateConfirmAndExpire(t *testing.T) {
	t.Parallel()

	f := setupBookingIntegrationDBWithCapacity(t, 10)
	ctx := context.Background()

	workerCfg := booking.ExpirationWorkerConfig{
		Enabled:           true,
		PollInterval:      time.Second,
		BatchSize:         10,
		MaxBatchesPerTick: 10,
		ShutdownTimeout:   time.Second,
	}
	worker, err := booking.NewExpirationWorker(f.pool, workerCfg, nil)
	if err != nil {
		t.Fatalf("failed to create expiration worker: %v", err)
	}

	// Create 2 active reservations (to be confirmed) and 2 expired reservations
	// (to be raced between ConfirmReservationPayment and ExpirationWorker).
	activeIDs := make([]string, 2)
	activeAttempts := make([]string, 2)
	for i := range activeIDs {
		res := f.createReservation(t, 1)
		activeIDs[i] = res.ID
		activeAttempts[i] = testfixtures.NewPaymentAttempt(f.pool).
			WithReservationID(res.ID).
			WithAmountMinor(50000).
			WithStatus("succeeded").
			WithProviderOrderReference("ord_"+uuid.NewString()).
			WithCompletedNow().
			Create(t, ctx).ID
	}

	expiringIDs := make([]string, 2)
	expiringAttempts := make([]string, 2)
	for i := range expiringIDs {
		res := f.createReservation(t, 1)
		expiringIDs[i] = res.ID
		expiringAttempts[i] = testfixtures.NewPaymentAttempt(f.pool).
			WithReservationID(res.ID).
			WithAmountMinor(50000).
			WithStatus("succeeded").
			WithProviderOrderReference("ord_"+uuid.NewString()).
			WithCompletedNow().
			Create(t, ctx).ID
	}

	if _, err := f.pool.Exec(ctx, `
		UPDATE reservations
		SET expires_at = now() - interval '1 second'
		WHERE id = ANY($1)
	`, expiringIDs); err != nil {
		t.Fatalf("failed to backdate expiring reservations: %v", err)
	}

	const (
		createWorkers = 4
		expireWorkers = 4
	)

	start := make(chan struct{})
	var wg sync.WaitGroup

	createErrs := make([]error, createWorkers)
	for i := range createWorkers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start

			_, err := f.service.CreateReservation(
				ctx,
				f.customerID,
				f.eventID,
				booking.CreateReservationRequest{
					TicketCategoryID: f.categoryID,
					Quantity:         1,
				},
				uuid.NewString(),
			)
			createErrs[idx] = err
		}(i)
	}

	confirmErrs := make([]error, 4)
	confirmResults := make([]booking.ConfirmationResult, 4)
	confirmTargets := []struct {
		resID     string
		attemptID string
	}{
		{activeIDs[0], activeAttempts[0]},
		{activeIDs[1], activeAttempts[1]},
		{expiringIDs[0], expiringAttempts[0]},
		{expiringIDs[1], expiringAttempts[1]},
	}

	for i, target := range confirmTargets {
		wg.Add(1)
		go func(idx int, resID, attemptID string) {
			defer wg.Done()
			<-start

			tx, err := f.pool.Begin(ctx)
			if err != nil {
				confirmErrs[idx] = err
				return
			}
			defer func() { _ = tx.Rollback(ctx) }()

			res, err := f.service.ConfirmReservationPayment(ctx, tx, resID, attemptID)
			if err != nil {
				confirmErrs[idx] = err
				return
			}
			if err := tx.Commit(ctx); err != nil {
				confirmErrs[idx] = err
				return
			}
			confirmResults[idx] = res
		}(i, target.resID, target.attemptID)
	}

	expireErrs := make([]error, expireWorkers)
	for i := range expireWorkers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start

			_, err := worker.ProcessNextBatch(ctx)
			expireErrs[idx] = err
		}(i)
	}

	close(start)
	wg.Wait()

	for i, err := range createErrs {
		if err != nil {
			t.Errorf("create worker %d returned unexpected error: %v", i, err)
		}
	}
	for i, err := range expireErrs {
		if err != nil {
			t.Errorf("expire worker %d returned unexpected error: %v", i, err)
		}
	}
	for i, err := range confirmErrs {
		if err != nil {
			t.Errorf("confirm worker %d returned unexpected error: %v", i, err)
		}
	}

	// Active reservations must be confirmed with exactly 1 booking each.
	for i := range activeIDs {
		if confirmResults[i].Status != booking.ConfirmationStatusConfirmed {
			t.Errorf("active reservation %s: expected confirmed, got %+v", activeIDs[i], confirmResults[i])
		}
	}

	// Expiring reservations must be rejected as ineligible (never confirmed) and marked expired.
	for i := range expiringIDs {
		res := confirmResults[2+i]
		if res.Status != booking.ConfirmationStatusIneligible {
			t.Errorf("expiring reservation %s: expected ineligible, got %+v", expiringIDs[i], res)
		}
		if !errors.Is(res.IneligibleReason, booking.ErrReservationExpired) &&
			!errors.Is(res.IneligibleReason, booking.ErrReservationNotHeld) {
			t.Errorf("expiring reservation %s: unexpected ineligible reason: %v", expiringIDs[i], res.IneligibleReason)
		}

		var status string
		var bookingCount int
		if err := f.pool.QueryRow(ctx, `SELECT status FROM reservations WHERE id = $1`, expiringIDs[i]).Scan(&status); err != nil {
			t.Fatalf("failed to query expiring reservation status: %v", err)
		}
		if err := f.pool.QueryRow(ctx, `SELECT COUNT(*) FROM bookings WHERE reservation_id = $1`, expiringIDs[i]).Scan(&bookingCount); err != nil {
			t.Fatalf("failed to count bookings for expiring reservation: %v", err)
		}
		if status != "expired" || bookingCount != 0 {
			t.Errorf("expiring reservation %s: expected status=expired and bookings=0, got status=%s bookings=%d", expiringIDs[i], status, bookingCount)
		}
	}

	// Verify inventory conservation: total = available + reserved + sold,
	// and reserved/sold match reservation table sums.
	totalQty, availableQty, reservedQty, soldQty := f.queryInventoryState(t, ctx)

	if availableQty+reservedQty+soldQty != totalQty {
		t.Fatalf("inventory conservation violated: total=%d available=%d reserved=%d sold=%d", totalQty, availableQty, reservedQty, soldQty)
	}
	if reservedQty != createWorkers || soldQty != int32(len(activeIDs)) {
		t.Fatalf("unexpected inventory counters: reserved=%d (want %d), sold=%d (want %d)", reservedQty, createWorkers, soldQty, len(activeIDs))
	}
}

func TestExpirationWorker_ConcurrentWorkersSkipLocked(t *testing.T) {
	t.Parallel()

	const (
		totalReservations = 8
		workerCount       = 4
	)

	f := setupBookingIntegrationDBWithCapacity(t, 10)
	ctx := context.Background()

	reservationIDs := make([]string, totalReservations)
	for i := range totalReservations {
		reservationIDs[i] = f.createReservation(t, 1).ID
	}

	if _, err := f.pool.Exec(ctx, `
		UPDATE reservations
		SET expires_at = now() - interval '1 minute'
		WHERE id = ANY($1)
	`, reservationIDs); err != nil {
		t.Fatalf("failed to backdate reservations: %v", err)
	}

	workerCfg := booking.ExpirationWorkerConfig{
		Enabled:           true,
		PollInterval:      time.Second,
		BatchSize:         2,
		MaxBatchesPerTick: 10,
		ShutdownTimeout:   time.Second,
	}

	workers := make([]*booking.ExpirationWorker, workerCount)
	for i := range workerCount {
		w, err := booking.NewExpirationWorker(f.pool, workerCfg, nil)
		if err != nil {
			t.Fatalf("failed to create expiration worker %d: %v", i, err)
		}
		workers[i] = w
	}

	expiredCounts := make([]int, workerCount)
	workerErrs := make([]error, workerCount)
	start := make(chan struct{})
	var wg sync.WaitGroup

	for i := range workerCount {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start

			for {
				n, err := workers[idx].ProcessNextBatch(ctx)
				if err != nil {
					workerErrs[idx] = err
					return
				}
				if n == 0 {
					return
				}
				expiredCounts[idx] += n
			}
		}(i)
	}

	close(start)
	wg.Wait()

	totalExpired := 0
	for i := range workerCount {
		if workerErrs[i] != nil {
			t.Errorf("worker %d returned error: %v", i, workerErrs[i])
		}
		totalExpired += expiredCounts[i]
	}

	if totalExpired != totalReservations {
		t.Fatalf("expected total expired count %d across workers, got %d (per-worker=%v)", totalReservations, totalExpired, expiredCounts)
	}

	var expiredInDB int
	if err := f.pool.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM reservations
		WHERE id = ANY($1) AND status = 'expired'
	`, reservationIDs).Scan(&expiredInDB); err != nil {
		t.Fatalf("failed to count expired reservations: %v", err)
	}
	if expiredInDB != totalReservations {
		t.Fatalf("expected %d expired reservations in DB, got %d", totalReservations, expiredInDB)
	}

	totalQty, availableQty, reservedQty, soldQty := f.queryInventoryState(t, ctx)

	if availableQty != totalQty || reservedQty != 0 || soldQty != 0 {
		t.Fatalf("unexpected inventory after expiration: total=%d available=%d reserved=%d sold=%d", totalQty, availableQty, reservedQty, soldQty)
	}
}

func TestCreateReservation_RejectsEndedEvent(t *testing.T) {
	t.Parallel()

	f := setupBookingIntegrationDB(t)
	ctx := context.Background()

	now := time.Now().UTC()
	if _, err := f.pool.Exec(ctx, `
		UPDATE venue_bookings vb
		SET starts_at = $2, ends_at = $3
		FROM events e
		WHERE e.id = $1 AND vb.id = e.venue_booking_id
	`, f.eventID, now.Add(-2*time.Hour), now.Add(-1*time.Hour)); err != nil {
		t.Fatalf("failed to move event to the past: %v", err)
	}

	_, err := f.service.CreateReservation(
		ctx,
		f.customerID,
		f.eventID,
		booking.CreateReservationRequest{
			TicketCategoryID: f.categoryID,
			Quantity:         1,
		},
		uuid.NewString(),
	)
	if !errors.Is(err, booking.ErrEventEnded) {
		t.Fatalf("expected ErrEventEnded, got %v", err)
	}
}

func TestCreateReservation_AllowsOngoingEvent(t *testing.T) {
	t.Parallel()

	f := setupBookingIntegrationDB(t)
	ctx := context.Background()

	now := time.Now().UTC()
	if _, err := f.pool.Exec(ctx, `
		UPDATE venue_bookings vb
		SET starts_at = $2, ends_at = $3
		FROM events e
		WHERE e.id = $1 AND vb.id = e.venue_booking_id
	`, f.eventID, now.Add(-1*time.Hour), now.Add(1*time.Hour)); err != nil {
		t.Fatalf("failed to move event to ongoing window: %v", err)
	}

	resp, err := f.service.CreateReservation(
		ctx,
		f.customerID,
		f.eventID,
		booking.CreateReservationRequest{
			TicketCategoryID: f.categoryID,
			Quantity:         1,
		},
		uuid.NewString(),
	)
	if err != nil {
		t.Fatalf("expected ongoing event reservation to succeed, got %v", err)
	}
	if resp.Status != "held" {
		t.Fatalf("expected held status, got %s", resp.Status)
	}
}

func TestConfirmReservationPayment_RejectsEndedEvent(t *testing.T) {
	t.Parallel()

	f := setupBookingIntegrationDB(t)
	ctx := context.Background()

	res := f.createReservation(t, 1)

	attemptID := uuid.NewString()
	if _, err := f.pool.Exec(ctx, `
		INSERT INTO payment_attempts (id, reservation_id, amount_minor, currency, status, provider, attempted_at, completed_at)
		VALUES ($1, $2, $3, $4, 'succeeded', 'simulator', now(), now())
	`, attemptID, res.ID, res.TotalPriceMinor, res.Currency); err != nil {
		t.Fatalf("failed to insert succeeded payment attempt: %v", err)
	}

	now := time.Now().UTC()
	if _, err := f.pool.Exec(ctx, `
		UPDATE venue_bookings vb
		SET starts_at = $2, ends_at = $3
		FROM events e
		WHERE e.id = $1 AND vb.id = e.venue_booking_id
	`, f.eventID, now.Add(-2*time.Hour), now.Add(-1*time.Hour)); err != nil {
		t.Fatalf("failed to move event to the past: %v", err)
	}

	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("failed to begin tx: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	result, err := f.service.ConfirmReservationPayment(ctx, tx, res.ID, attemptID)
	if err != nil {
		t.Fatalf("ConfirmReservationPayment returned unexpected error: %v", err)
	}
	if result.Status != booking.ConfirmationStatusIneligible {
		t.Fatalf("expected ineligible status, got %s", result.Status)
	}
	if !errors.Is(result.IneligibleReason, booking.ErrEventEnded) {
		t.Fatalf("expected ErrEventEnded, got %v", result.IneligibleReason)
	}
}
