package testfixtures

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Reservation represents a persisted reservations record.
type Reservation struct {
	ID                 string
	CustomerID         string
	TicketCategoryID   string
	Quantity           int32
	UnitPriceMinor     int64
	TotalPriceMinor    int64
	Currency           string
	Status             string
	CancellationReason *string
	ExpiresAt          time.Time
}

// ReservationBuilder builds and persists reservation records for tests.
type ReservationBuilder struct {
	db                 DBTX
	id                 string
	customerID         string
	ticketCategoryID   string
	quantity           int32
	unitPriceMinor     *int64
	totalPriceMinor    *int64
	currency           string
	status             string
	cancellationReason *string
	expiresAt          time.Time
	reserveInventory   bool
}

// NewReservation returns a ReservationBuilder with sensible defaults.
func NewReservation(db DBTX) *ReservationBuilder {
	return &ReservationBuilder{
		db:        db,
		quantity:  1,
		currency:  "INR",
		status:    "held",
		expiresAt: nowUTC().Add(15 * time.Minute),
	}
}

// WithID sets an explicit UUID for the reservation.
func (b *ReservationBuilder) WithID(id string) *ReservationBuilder {
	b.id = id
	return b
}

// WithCustomerID sets the customer user ID.
func (b *ReservationBuilder) WithCustomerID(customerID string) *ReservationBuilder {
	b.customerID = customerID
	return b
}

// WithTicketCategoryID sets the ticket category ID.
func (b *ReservationBuilder) WithTicketCategoryID(categoryID string) *ReservationBuilder {
	b.ticketCategoryID = categoryID
	return b
}

// WithQuantity sets the reserved ticket quantity (default 1).
func (b *ReservationBuilder) WithQuantity(quantity int32) *ReservationBuilder {
	b.quantity = quantity
	return b
}

// WithUnitPriceMinor overrides the unit price in minor currency units.
// When omitted, the price is read from the target ticket category.
func (b *ReservationBuilder) WithUnitPriceMinor(price int64) *ReservationBuilder {
	b.unitPriceMinor = &price
	return b
}

// WithTotalPriceMinor overrides the total price in minor currency units.
// When omitted, it defaults to quantity * unitPriceMinor.
func (b *ReservationBuilder) WithTotalPriceMinor(total int64) *ReservationBuilder {
	b.totalPriceMinor = &total
	return b
}

// WithCurrency sets the 3-letter currency code (default "INR").
func (b *ReservationBuilder) WithCurrency(currency string) *ReservationBuilder {
	b.currency = currency
	return b
}

// WithStatus sets the reservation status (default "held").
func (b *ReservationBuilder) WithStatus(status string) *ReservationBuilder {
	b.status = status
	return b
}

// WithCancellationReason sets the cancellation reason on the reservation.
func (b *ReservationBuilder) WithCancellationReason(reason string) *ReservationBuilder {
	b.cancellationReason = &reason
	return b
}

// WithExpiresAt sets the reservation expiration timestamp.
func (b *ReservationBuilder) WithExpiresAt(expiresAt time.Time) *ReservationBuilder {
	b.expiresAt = expiresAt.UTC()
	return b
}

// WithReserveInventory increments inventory.reserved_quantity by quantity when
// creating the reservation.
func (b *ReservationBuilder) WithReserveInventory() *ReservationBuilder {
	b.reserveInventory = true
	return b
}

// Create inserts the reservation into the database, provisioning a customer and
// event/category if omitted.
func (b *ReservationBuilder) Create(t *testing.T, ctx context.Context) Reservation {
	t.Helper()

	customerID := b.customerID
	if customerID == "" {
		customerID = NewUser(b.db).Create(t, ctx).ID
	}

	categoryID := b.ticketCategoryID
	var unitPrice int64
	if categoryID == "" {
		ev := NewEvent(b.db).Create(t, ctx)
		cat := ev.DefaultCategory(t)
		categoryID = cat.ID
		unitPrice = cat.PriceMinor
	} else if b.unitPriceMinor == nil {
		err := b.db.QueryRow(ctx, `
			SELECT price_minor
			FROM ticket_categories
			WHERE id = $1
		`, categoryID).Scan(&unitPrice)
		if err != nil {
			t.Fatalf("testfixtures: failed to look up price for ticket category %s: %v", categoryID, err)
		}
	}

	if b.unitPriceMinor != nil {
		unitPrice = *b.unitPriceMinor
	}

	totalPrice := int64(b.quantity) * unitPrice
	if b.totalPriceMinor != nil {
		totalPrice = *b.totalPriceMinor
	}

	id := b.id
	if id == "" {
		id = uuid.NewString()
	}

	var out Reservation
	err := b.db.QueryRow(ctx, `
		INSERT INTO reservations (
			id,
			customer_id,
			ticket_category_id,
			quantity,
			unit_price_minor,
			total_price_minor,
			currency,
			status,
			cancellation_reason,
			expires_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING
			id::text,
			customer_id::text,
			ticket_category_id::text,
			quantity,
			unit_price_minor,
			total_price_minor,
			currency,
			status,
			cancellation_reason,
			expires_at
	`,
		id,
		customerID,
		categoryID,
		b.quantity,
		unitPrice,
		totalPrice,
		b.currency,
		b.status,
		b.cancellationReason,
		b.expiresAt,
	).Scan(
		&out.ID,
		&out.CustomerID,
		&out.TicketCategoryID,
		&out.Quantity,
		&out.UnitPriceMinor,
		&out.TotalPriceMinor,
		&out.Currency,
		&out.Status,
		&out.CancellationReason,
		&out.ExpiresAt,
	)
	if err != nil {
		t.Fatalf("testfixtures: failed to create reservation: %v", err)
	}

	if b.reserveInventory {
		_, err = b.db.Exec(ctx, `
			UPDATE inventory
			SET reserved_quantity = reserved_quantity + $2
			WHERE ticket_category_id = $1
		`, categoryID, b.quantity)
		if err != nil {
			t.Fatalf("testfixtures: failed to reserve inventory for category %s: %v", categoryID, err)
		}
	}

	return out
}
