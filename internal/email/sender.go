package email

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ErrPermanentDelivery indicates that the email provider rejected the message
// permanently and retrying the same payload will not succeed.
var ErrPermanentDelivery = errors.New("email: permanent delivery failure")

// RetryAfterError wraps a transient delivery failure with a provider-requested
// minimum wait duration before the next retry attempt.
type RetryAfterError struct {
	RetryAfter time.Duration
	Err        error
}

func (e *RetryAfterError) Error() string {
	if e == nil {
		return ""
	}
	if e.Err == nil {
		return fmt.Sprintf("email: retry after %s", e.RetryAfter)
	}
	return fmt.Sprintf("%s (retry after %s)", e.Err.Error(), e.RetryAfter)
}

func (e *RetryAfterError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// Sender defines the contract for dispatching transactional email messages.
// It returns the provider-assigned message ID when available (empty for SMTP).
type Sender interface {
	Send(ctx context.Context, msg Message) (string, error)
}
