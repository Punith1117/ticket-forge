package testfixtures_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/Punith1117/ticket-forge/internal/config"
	"github.com/Punith1117/ticket-forge/internal/database"
	"github.com/Punith1117/ticket-forge/internal/testfixtures"
	"github.com/jackc/pgx/v5/pgxpool"
)

func setupTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()

	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	config.Load("../../.env")

	cfg := database.ConfigFromEnv()
	testDB := os.Getenv("TEST_POSTGRES_DB")
	if testDB == "" {
		t.Fatal("TEST_POSTGRES_DB must be set")
	}
	cfg.Database = testDB

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := database.NewPool(ctx, cfg)
	if err != nil {
		t.Fatalf("failed to connect to test database: %v", err)
	}
	t.Cleanup(pool.Close)

	return pool
}

func TestBuilders_DefaultsAndAutoChaining(t *testing.T) {
	pool := setupTestDB(t)
	ctx := context.Background()

	// Creating a Refund with zero config should auto-create PaymentAttempt -> Reservation -> Event -> VenueBooking -> Organizer -> User + Venue.
	refund := testfixtures.NewRefund(pool).Create(t, ctx)
	if refund.ID == "" || refund.PaymentAttemptID == nil || refund.AmountMinor != 50000 || refund.Status != "pending" {
		t.Fatalf("unexpected default refund: %+v", refund)
	}

	// Creating a Booking with zero config should auto-create a confirmed Reservation and its parent chain.
	booking := testfixtures.NewBooking(pool).Create(t, ctx)
	if booking.ID == "" || booking.ReservationID == "" || booking.Status != "confirmed" || booking.TotalPriceMinor != 50000 {
		t.Fatalf("unexpected default booking: %+v", booking)
	}
}

func TestBuilders_CustomizationsAndTx(t *testing.T) {
	pool := setupTestDB(t)
	ctx := context.Background()

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("failed to begin tx: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	testfixtures.SeedVenues(t, ctx, tx)
	venue := testfixtures.GetActiveVenue(t, ctx, tx)
	if venue.ID == "" || venue.Capacity <= 0 {
		t.Fatalf("unexpected seeded active venue: %+v", venue)
	}

	user := testfixtures.NewUser(tx).
		WithDisplayName("Custom Alice").
		WithEmailVerified().
		Create(t, ctx)
	if user.DisplayName != "Custom Alice" || user.EmailVerifiedAt.IsZero() {
		t.Fatalf("unexpected user: %+v", user)
	}

	session := testfixtures.NewSession(tx).
		WithUserID(user.ID).
		Create(t, ctx)
	if session.UserID != user.ID || session.RawToken == "" || session.TokenHash == "" {
		t.Fatalf("unexpected session: %+v", session)
	}

	org := testfixtures.NewOrganizer(tx).
		WithUserID(user.ID).
		WithDisplayName("Alice Events").
		Create(t, ctx)
	if org.UserID != user.ID || org.DisplayName != "Alice Events" {
		t.Fatalf("unexpected organizer: %+v", org)
	}

	vb := testfixtures.NewVenueBooking(tx).
		WithOrganizerID(org.ID).
		WithVenueID(venue.ID).
		WithDuration(2 * time.Hour).
		Create(t, ctx)
	if vb.EndsAt.Sub(vb.StartsAt) != 2*time.Hour {
		t.Fatalf("expected 2h venue booking, got %s", vb.EndsAt.Sub(vb.StartsAt))
	}

	ev := testfixtures.NewEvent(tx).
		WithVenueBookingID(vb.ID).
		WithTitle("Custom Conf").
		WithBookingStatus("paused").
		WithTicketCategory("VIP", 75000, 50).
		WithCategory(testfixtures.TicketCategorySpec{
			Name:             "Early Bird",
			PriceMinor:       25000,
			Capacity:         30,
			IsActive:         true,
			ReservedQuantity: 2,
			SoldQuantity:     3,
		}).
		Create(t, ctx)
	if ev.OrganizerProfileID != org.ID || len(ev.Categories) != 2 || ev.BookingStatus != "paused" {
		t.Fatalf("unexpected event: %+v", ev)
	}

	res := testfixtures.NewReservation(tx).
		WithCustomerID(user.ID).
		WithTicketCategoryID(ev.Categories[0].ID).
		WithQuantity(3).
		WithReserveInventory().
		Create(t, ctx)
	if res.TotalPriceMinor != 225000 || res.UnitPriceMinor != 75000 {
		t.Fatalf("unexpected reservation pricing: %+v", res)
	}

	var reserved int32
	if err := tx.QueryRow(ctx, `SELECT reserved_quantity FROM inventory WHERE ticket_category_id = $1`, ev.Categories[0].ID).Scan(&reserved); err != nil {
		t.Fatalf("failed to query inventory: %v", err)
	}
	if reserved != 3 {
		t.Fatalf("expected reserved_quantity=3, got %d", reserved)
	}

	pa := testfixtures.NewPaymentAttempt(tx).
		WithReservationID(res.ID).
		WithStatus("initializing").
		Create(t, ctx)
	if pa.InitClaimToken == nil || pa.InitLeaseExpiresAt == nil || pa.AmountMinor != 225000 {
		t.Fatalf("unexpected initializing payment attempt: %+v", pa)
	}
}
