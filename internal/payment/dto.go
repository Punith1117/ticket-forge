package payment

import "time"

// CheckoutSessionResponse is returned to the authenticated customer after checkout session creation.
type CheckoutSessionResponse struct {
	PaymentAttemptID     string    `json:"payment_attempt_id"`
	ReservationID        string    `json:"reservation_id"`
	Provider             string    `json:"provider"`
	ProviderSessionID    string    `json:"provider_session_id"`
	CheckoutURL          string    `json:"checkout_url"`
	AmountMinor          int64     `json:"amount_minor"`
	Currency             string    `json:"currency"`
	Status               string    `json:"status"`
	ReservationExpiresAt time.Time `json:"reservation_expires_at"`
	Reused               bool      `json:"-"`
}

type PaymentAttemptItem struct {
	ID                        string     `json:"id"`
	ReservationID             string     `json:"reservation_id"`
	EventID                   string     `json:"event_id"`
	EventTitle                string     `json:"event_title"`
	AmountMinor               int64      `json:"amount_minor"`
	Currency                  string     `json:"currency"`
	Status                    string     `json:"status"`
	Provider                  string     `json:"provider"`
	ProviderReference         *string    `json:"provider_reference,omitempty"`
	ProviderCheckoutSessionID *string    `json:"provider_checkout_session_id,omitempty"`
	CheckoutURL               *string    `json:"checkout_url,omitempty"`
	FailureReason             *string    `json:"failure_reason,omitempty"`
	ExpiresAt                 *time.Time `json:"expires_at,omitempty"`
	AttemptedAt               time.Time  `json:"attempted_at"`
	CompletedAt               *time.Time `json:"completed_at,omitempty"`
}

type ListMyPaymentsResponse struct {
	Payments []PaymentAttemptItem `json:"payments"`
}

type GetPaymentResponse struct {
	Payment PaymentAttemptItem `json:"payment"`
}

type RefundItem struct {
	ID                      string     `json:"id"`
	BookingID               *string    `json:"booking_id,omitempty"`
	ReservationID           string     `json:"reservation_id"`
	PaymentAttemptID        string     `json:"payment_attempt_id"`
	EventID                 string     `json:"event_id"`
	EventTitle              string     `json:"event_title"`
	AmountMinor             int64      `json:"amount_minor"`
	Currency                string     `json:"currency"`
	Status                  string     `json:"status"`
	ProviderRefundReference *string    `json:"provider_refund_reference,omitempty"`
	FailureReason           *string    `json:"failure_reason,omitempty"`
	CreatedAt               time.Time  `json:"created_at"`
	CompletedAt             *time.Time `json:"completed_at,omitempty"`
}

type ListMyRefundsResponse struct {
	Refunds []RefundItem `json:"refunds"`
}
