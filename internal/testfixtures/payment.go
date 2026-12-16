package testfixtures

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

// PaymentAttempt represents a persisted payment_attempts record.
type PaymentAttempt struct {
	ID                        string
	ReservationID             string
	AmountMinor               int64
	Currency                  string
	Status                    string
	Provider                  string
	ProviderReference         *string
	ProviderOrderReference    *string
	ProviderCheckoutSessionID *string
	CheckoutURL               *string
	FailureReason             *string
	ExpiresAt                 *time.Time
	CompletedAt               *time.Time
	InitClaimToken            *string
	InitLeaseExpiresAt        *time.Time
}

// PaymentAttemptBuilder builds and persists payment_attempts records for tests.
type PaymentAttemptBuilder struct {
	db                        DBTX
	id                        string
	reservationID             string
	amountMinor               *int64
	currency                  string
	status                    string
	provider                  string
	providerReference         *string
	providerOrderReference    *string
	providerCheckoutSessionID *string
	checkoutURL               *string
	failureReason             *string
	expiresAt                 *time.Time
	completedAt               *time.Time
	initClaimToken            *string
	initLeaseExpiresAt        *time.Time
}

// NewPaymentAttempt returns a PaymentAttemptBuilder with sensible defaults.
func NewPaymentAttempt(db DBTX) *PaymentAttemptBuilder {
	return &PaymentAttemptBuilder{
		db:       db,
		currency: "INR",
		status:   "pending",
		provider: "simulator",
	}
}

// WithID sets an explicit UUID for the payment attempt.
func (b *PaymentAttemptBuilder) WithID(id string) *PaymentAttemptBuilder {
	b.id = id
	return b
}

// WithReservationID associates the payment attempt with an existing reservation.
func (b *PaymentAttemptBuilder) WithReservationID(reservationID string) *PaymentAttemptBuilder {
	b.reservationID = reservationID
	return b
}

// WithAmountMinor overrides the payment amount in minor currency units.
func (b *PaymentAttemptBuilder) WithAmountMinor(amount int64) *PaymentAttemptBuilder {
	b.amountMinor = &amount
	return b
}

// WithCurrency sets the 3-letter currency code (default "INR").
func (b *PaymentAttemptBuilder) WithCurrency(currency string) *PaymentAttemptBuilder {
	b.currency = currency
	return b
}

// WithStatus sets the payment attempt status (default "pending").
func (b *PaymentAttemptBuilder) WithStatus(status string) *PaymentAttemptBuilder {
	b.status = status
	return b
}

// WithProvider sets the payment provider name (default "simulator").
func (b *PaymentAttemptBuilder) WithProvider(provider string) *PaymentAttemptBuilder {
	b.provider = provider
	return b
}

// WithProviderReference sets the provider payment reference.
func (b *PaymentAttemptBuilder) WithProviderReference(ref string) *PaymentAttemptBuilder {
	b.providerReference = &ref
	return b
}

// WithProviderOrderReference sets the provider order reference.
func (b *PaymentAttemptBuilder) WithProviderOrderReference(ref string) *PaymentAttemptBuilder {
	b.providerOrderReference = &ref
	return b
}

// WithProviderCheckoutSessionID sets the provider checkout session ID.
func (b *PaymentAttemptBuilder) WithProviderCheckoutSessionID(sessionID string) *PaymentAttemptBuilder {
	b.providerCheckoutSessionID = &sessionID
	return b
}

// WithCheckoutURL sets the hosted checkout URL.
func (b *PaymentAttemptBuilder) WithCheckoutURL(url string) *PaymentAttemptBuilder {
	b.checkoutURL = &url
	return b
}

// WithFailureReason sets the failure reason.
func (b *PaymentAttemptBuilder) WithFailureReason(reason string) *PaymentAttemptBuilder {
	b.failureReason = &reason
	return b
}

// WithExpiresAt sets the payment attempt expiration timestamp.
func (b *PaymentAttemptBuilder) WithExpiresAt(t time.Time) *PaymentAttemptBuilder {
	v := t.UTC()
	b.expiresAt = &v
	return b
}

// WithCompletedAt sets the completion timestamp.
func (b *PaymentAttemptBuilder) WithCompletedAt(t time.Time) *PaymentAttemptBuilder {
	v := t.UTC()
	b.completedAt = &v
	return b
}

// WithCompletedNow sets the completion timestamp to now UTC.
func (b *PaymentAttemptBuilder) WithCompletedNow() *PaymentAttemptBuilder {
	t := nowUTC()
	b.completedAt = &t
	return b
}

// WithInitClaimToken sets the initialization claim token (used when status is "initializing").
func (b *PaymentAttemptBuilder) WithInitClaimToken(token string) *PaymentAttemptBuilder {
	b.initClaimToken = &token
	return b
}

// WithInitLeaseExpiresAt sets the initialization lease expiration (used when status is "initializing").
func (b *PaymentAttemptBuilder) WithInitLeaseExpiresAt(t time.Time) *PaymentAttemptBuilder {
	v := t.UTC()
	b.initLeaseExpiresAt = &v
	return b
}

// Create inserts the payment attempt into the database, provisioning a
// reservation if omitted and satisfying initialization lease constraints.
func (b *PaymentAttemptBuilder) Create(t *testing.T, ctx context.Context) PaymentAttempt {
	t.Helper()

	id := b.id
	if id == "" {
		id = uuid.NewString()
	}

	reservationID := b.reservationID
	var amountMinor int64
	if reservationID == "" {
		res := NewReservation(b.db).Create(t, ctx)
		reservationID = res.ID
		amountMinor = res.TotalPriceMinor
	} else if b.amountMinor == nil {
		err := b.db.QueryRow(ctx, `
			SELECT total_price_minor
			FROM reservations
			WHERE id = $1
		`, reservationID).Scan(&amountMinor)
		if err != nil {
			t.Fatalf("testfixtures: failed to look up reservation %s amount: %v", reservationID, err)
		}
	}

	if b.amountMinor != nil {
		amountMinor = *b.amountMinor
	}
	if amountMinor <= 0 {
		amountMinor = 50000
	}

	initClaimToken := b.initClaimToken
	initLeaseExpiresAt := b.initLeaseExpiresAt
	if b.status == "initializing" {
		if initClaimToken == nil {
			tok := uuid.NewString()
			initClaimToken = &tok
		}
		if initLeaseExpiresAt == nil {
			exp := nowUTC().Add(30 * time.Second)
			initLeaseExpiresAt = &exp
		}
	} else {
		initClaimToken = nil
		initLeaseExpiresAt = nil
	}

	var out PaymentAttempt
	err := b.db.QueryRow(ctx, `
		INSERT INTO payment_attempts (
			id,
			reservation_id,
			amount_minor,
			currency,
			status,
			provider,
			provider_reference,
			provider_order_reference,
			provider_checkout_session_id,
			checkout_url,
			failure_reason,
			expires_at,
			completed_at,
			init_claim_token,
			init_lease_expires_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
		RETURNING
			id::text,
			reservation_id::text,
			amount_minor,
			currency,
			status,
			provider,
			provider_reference,
			provider_order_reference,
			provider_checkout_session_id,
			checkout_url,
			failure_reason,
			expires_at,
			completed_at,
			init_claim_token::text,
			init_lease_expires_at
	`,
		id,
		reservationID,
		amountMinor,
		b.currency,
		b.status,
		b.provider,
		b.providerReference,
		b.providerOrderReference,
		b.providerCheckoutSessionID,
		b.checkoutURL,
		b.failureReason,
		b.expiresAt,
		b.completedAt,
		initClaimToken,
		initLeaseExpiresAt,
	).Scan(
		&out.ID,
		&out.ReservationID,
		&out.AmountMinor,
		&out.Currency,
		&out.Status,
		&out.Provider,
		&out.ProviderReference,
		&out.ProviderOrderReference,
		&out.ProviderCheckoutSessionID,
		&out.CheckoutURL,
		&out.FailureReason,
		&out.ExpiresAt,
		&out.CompletedAt,
		&out.InitClaimToken,
		&out.InitLeaseExpiresAt,
	)
	if err != nil {
		t.Fatalf("testfixtures: failed to create payment attempt: %v", err)
	}

	return out
}

// Booking represents a persisted bookings record.
type Booking struct {
	ID               string
	ReservationID    string
	CustomerID       string
	PaymentAttemptID *string
	Quantity         int32
	UnitPriceMinor   int64
	TotalPriceMinor  int64
	Currency         string
	Status           string
	ConfirmedAt      time.Time
}

// BookingBuilder builds and persists confirmed/cancelled booking records for tests.
type BookingBuilder struct {
	db               DBTX
	id               string
	reservationID    string
	customerID       string
	paymentAttemptID *string
	quantity         *int32
	unitPriceMinor   *int64
	totalPriceMinor  *int64
	currency         string
	status           string
	confirmedAt      time.Time
}

// NewBooking returns a BookingBuilder with sensible defaults.
func NewBooking(db DBTX) *BookingBuilder {
	return &BookingBuilder{
		db:          db,
		currency:    "INR",
		status:      "confirmed",
		confirmedAt: nowUTC(),
	}
}

// WithID sets an explicit UUID for the booking.
func (b *BookingBuilder) WithID(id string) *BookingBuilder {
	b.id = id
	return b
}

// WithReservationID associates the booking with an existing reservation.
func (b *BookingBuilder) WithReservationID(reservationID string) *BookingBuilder {
	b.reservationID = reservationID
	return b
}

// WithCustomerID sets the customer user ID.
func (b *BookingBuilder) WithCustomerID(customerID string) *BookingBuilder {
	b.customerID = customerID
	return b
}

// WithPaymentAttemptID sets the settling payment attempt ID.
func (b *BookingBuilder) WithPaymentAttemptID(attemptID string) *BookingBuilder {
	b.paymentAttemptID = &attemptID
	return b
}

// WithQuantity overrides the booking quantity.
func (b *BookingBuilder) WithQuantity(quantity int32) *BookingBuilder {
	b.quantity = &quantity
	return b
}

// WithUnitPriceMinor overrides the unit price in minor currency units.
func (b *BookingBuilder) WithUnitPriceMinor(price int64) *BookingBuilder {
	b.unitPriceMinor = &price
	return b
}

// WithTotalPriceMinor overrides the total price in minor currency units.
func (b *BookingBuilder) WithTotalPriceMinor(total int64) *BookingBuilder {
	b.totalPriceMinor = &total
	return b
}

// WithCurrency sets the 3-letter currency code (default "INR").
func (b *BookingBuilder) WithCurrency(currency string) *BookingBuilder {
	b.currency = currency
	return b
}

// WithStatus sets the booking status (default "confirmed").
func (b *BookingBuilder) WithStatus(status string) *BookingBuilder {
	b.status = status
	return b
}

// WithConfirmedAt sets the confirmation timestamp.
func (b *BookingBuilder) WithConfirmedAt(t time.Time) *BookingBuilder {
	b.confirmedAt = t.UTC()
	return b
}

// Create inserts the booking into the database, provisioning a confirmed
// reservation if omitted.
func (b *BookingBuilder) Create(t *testing.T, ctx context.Context) Booking {
	t.Helper()

	id := b.id
	if id == "" {
		id = uuid.NewString()
	}

	reservationID := b.reservationID
	customerID := b.customerID
	var qty int32
	var unitPrice int64
	var totalPrice int64
	currency := b.currency

	if reservationID == "" {
		res := NewReservation(b.db).WithStatus("confirmed").Create(t, ctx)
		reservationID = res.ID
		if customerID == "" {
			customerID = res.CustomerID
		}
		qty = res.Quantity
		unitPrice = res.UnitPriceMinor
		totalPrice = res.TotalPriceMinor
	} else {
		var resCustomerID, resCurrency string
		err := b.db.QueryRow(ctx, `
			SELECT customer_id::text, quantity, unit_price_minor, total_price_minor, currency
			FROM reservations
			WHERE id = $1
		`, reservationID).Scan(&resCustomerID, &qty, &unitPrice, &totalPrice, &resCurrency)
		if err != nil {
			t.Fatalf("testfixtures: failed to look up reservation %s: %v", reservationID, err)
		}
		if customerID == "" {
			customerID = resCustomerID
		}
		if currency == "" {
			currency = resCurrency
		}
	}

	if b.quantity != nil {
		qty = *b.quantity
	}
	if b.unitPriceMinor != nil {
		unitPrice = *b.unitPriceMinor
	}
	if b.totalPriceMinor != nil {
		totalPrice = *b.totalPriceMinor
	} else {
		totalPrice = int64(qty) * unitPrice
	}

	var out Booking
	err := b.db.QueryRow(ctx, `
		INSERT INTO bookings (
			id,
			reservation_id,
			customer_id,
			payment_attempt_id,
			quantity,
			unit_price_minor,
			total_price_minor,
			currency,
			status,
			confirmed_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING
			id::text,
			reservation_id::text,
			customer_id::text,
			payment_attempt_id::text,
			quantity,
			unit_price_minor,
			total_price_minor,
			currency,
			status,
			confirmed_at
	`,
		id,
		reservationID,
		customerID,
		b.paymentAttemptID,
		qty,
		unitPrice,
		totalPrice,
		currency,
		b.status,
		b.confirmedAt,
	).Scan(
		&out.ID,
		&out.ReservationID,
		&out.CustomerID,
		&out.PaymentAttemptID,
		&out.Quantity,
		&out.UnitPriceMinor,
		&out.TotalPriceMinor,
		&out.Currency,
		&out.Status,
		&out.ConfirmedAt,
	)
	if err != nil {
		t.Fatalf("testfixtures: failed to create booking: %v", err)
	}

	return out
}

// Refund represents a persisted refunds record.
type Refund struct {
	ID                      string
	BookingID               *string
	PaymentAttemptID        *string
	AmountMinor             int64
	Currency                string
	Status                  string
	FailureReason           *string
	ProviderRefundReference *string
	IdempotencyKey          string
	CompletedAt             *time.Time
}

// RefundBuilder builds and persists refund records for tests.
type RefundBuilder struct {
	db                      DBTX
	id                      string
	bookingID               *string
	paymentAttemptID        *string
	amountMinor             *int64
	currency                string
	status                  string
	failureReason           *string
	providerRefundReference *string
	idempotencyKey          string
	completedAt             *time.Time
}

// NewRefund returns a RefundBuilder with sensible defaults.
func NewRefund(db DBTX) *RefundBuilder {
	return &RefundBuilder{
		db:       db,
		currency: "INR",
		status:   "pending",
	}
}

// WithID sets an explicit UUID for the refund.
func (b *RefundBuilder) WithID(id string) *RefundBuilder {
	b.id = id
	return b
}

// WithBookingID associates the refund with a booking.
func (b *RefundBuilder) WithBookingID(bookingID string) *RefundBuilder {
	b.bookingID = &bookingID
	return b
}

// WithPaymentAttemptID associates the refund with a payment attempt.
func (b *RefundBuilder) WithPaymentAttemptID(attemptID string) *RefundBuilder {
	b.paymentAttemptID = &attemptID
	return b
}

// WithAmountMinor sets the refund amount in minor currency units.
func (b *RefundBuilder) WithAmountMinor(amount int64) *RefundBuilder {
	b.amountMinor = &amount
	return b
}

// WithCurrency sets the 3-letter currency code (default "INR").
func (b *RefundBuilder) WithCurrency(currency string) *RefundBuilder {
	b.currency = currency
	return b
}

// WithStatus sets the refund status (default "pending").
func (b *RefundBuilder) WithStatus(status string) *RefundBuilder {
	b.status = status
	return b
}

// WithFailureReason sets the refund failure reason.
func (b *RefundBuilder) WithFailureReason(reason string) *RefundBuilder {
	b.failureReason = &reason
	return b
}

// WithProviderRefundReference sets the provider refund reference.
func (b *RefundBuilder) WithProviderRefundReference(ref string) *RefundBuilder {
	b.providerRefundReference = &ref
	return b
}

// WithIdempotencyKey sets the refund idempotency key.
func (b *RefundBuilder) WithIdempotencyKey(key string) *RefundBuilder {
	b.idempotencyKey = key
	return b
}

// WithCompletedAt sets the refund completion timestamp.
func (b *RefundBuilder) WithCompletedAt(t time.Time) *RefundBuilder {
	v := t.UTC()
	b.completedAt = &v
	return b
}

// WithCompletedNow sets the refund completion timestamp to now UTC.
func (b *RefundBuilder) WithCompletedNow() *RefundBuilder {
	t := nowUTC()
	b.completedAt = &t
	return b
}

// Create inserts the refund into the database, provisioning a succeeded payment
// attempt if neither PaymentAttemptID nor BookingID was set.
func (b *RefundBuilder) Create(t *testing.T, ctx context.Context) Refund {
	t.Helper()

	id := b.id
	if id == "" {
		id = uuid.NewString()
	}

	paymentAttemptID := b.paymentAttemptID
	if paymentAttemptID == nil && b.bookingID == nil {
		pa := NewPaymentAttempt(b.db).
			WithStatus("succeeded").
			WithCompletedNow().
			Create(t, ctx)
		paymentAttemptID = &pa.ID
	}

	var amountMinor int64
	if b.amountMinor != nil {
		amountMinor = *b.amountMinor
	} else if paymentAttemptID != nil {
		err := b.db.QueryRow(ctx, `
			SELECT amount_minor
			FROM payment_attempts
			WHERE id = $1
		`, *paymentAttemptID).Scan(&amountMinor)
		if err != nil {
			t.Fatalf("testfixtures: failed to look up payment attempt %s amount: %v", *paymentAttemptID, err)
		}
	} else {
		amountMinor = 50000
	}

	var out Refund
	err := b.db.QueryRow(ctx, `
		INSERT INTO refunds (
			id,
			booking_id,
			payment_attempt_id,
			amount_minor,
			currency,
			status,
			failure_reason,
			provider_refund_reference,
			idempotency_key,
			completed_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING
			id::text,
			booking_id::text,
			payment_attempt_id::text,
			amount_minor,
			currency,
			status,
			failure_reason,
			provider_refund_reference,
			idempotency_key,
			completed_at
	`,
		id,
		b.bookingID,
		paymentAttemptID,
		amountMinor,
		b.currency,
		b.status,
		b.failureReason,
		b.providerRefundReference,
		b.idempotencyKey,
		b.completedAt,
	).Scan(
		&out.ID,
		&out.BookingID,
		&out.PaymentAttemptID,
		&out.AmountMinor,
		&out.Currency,
		&out.Status,
		&out.FailureReason,
		&out.ProviderRefundReference,
		&out.IdempotencyKey,
		&out.CompletedAt,
	)
	if err != nil {
		t.Fatalf("testfixtures: failed to create refund: %v", err)
	}

	return out
}
