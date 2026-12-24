package email

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/resend/resend-go/v4"
)

const defaultResendTimeout = 10 * time.Second

// ResendConfig holds configuration for the Resend transactional email transport.
type ResendConfig struct {
	APIKey     string
	From       string
	Timeout    time.Duration
	HTTPClient *http.Client // Optional; used mainly in tests.
}

// ResendConfigFromEnv reads Resend configuration from environment variables.
// EMAIL_FROM is preferred, falling back to SMTP_FROM. There is no default From
// address because Resend requires a verified sending domain.
func ResendConfigFromEnv() ResendConfig {
	from := strings.TrimSpace(os.Getenv("EMAIL_FROM"))
	if from == "" {
		from = strings.TrimSpace(os.Getenv("SMTP_FROM"))
	}

	timeout := defaultResendTimeout
	if raw := strings.TrimSpace(os.Getenv("RESEND_TIMEOUT")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil {
			timeout = d
		}
	}

	return ResendConfig{
		APIKey:  strings.TrimSpace(os.Getenv("RESEND_API_KEY")),
		From:    from,
		Timeout: timeout,
	}
}

// Validate ensures the Resend configuration has an API key, a valid sender
// address, and a positive HTTP timeout.
func (c ResendConfig) Validate() error {
	if strings.TrimSpace(c.APIKey) == "" {
		return fmt.Errorf("%w: resend api key cannot be empty", ErrInvalidConfig)
	}
	if strings.TrimSpace(c.From) == "" {
		return fmt.Errorf("%w: from address cannot be empty", ErrInvalidConfig)
	}
	if strings.ContainsAny(c.From, "\r\n") {
		return fmt.Errorf("%w: from address contains newline characters", ErrInvalidConfig)
	}
	if _, err := mail.ParseAddress(c.From); err != nil {
		return fmt.Errorf("%w: invalid from address %q: %v", ErrInvalidConfig, c.From, err)
	}
	if c.Timeout <= 0 {
		return fmt.Errorf("%w: resend timeout must be positive, got %s", ErrInvalidConfig, c.Timeout)
	}
	return nil
}

// ResendSender implements the Sender interface using the official Resend Go SDK.
type ResendSender struct {
	cfg    ResendConfig
	client *resend.Client
}

// NewResendSender constructs and validates a new ResendSender.
func NewResendSender(cfg ResendConfig) (*ResendSender, error) {
	if cfg.Timeout == 0 {
		cfg.Timeout = defaultResendTimeout
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: cfg.Timeout}
	}

	client := resend.NewCustomClient(httpClient, strings.TrimSpace(cfg.APIKey))
	return &ResendSender{
		cfg:    cfg,
		client: client,
	}, nil
}

// Send dispatches an email message via Resend and returns the provider message ID.
func (s *ResendSender) Send(ctx context.Context, msg Message) (string, error) {
	if err := msg.Validate(); err != nil {
		return "", err
	}

	if err := ctx.Err(); err != nil {
		return "", err
	}

	effectiveFrom := strings.TrimSpace(msg.From)
	if effectiveFrom == "" {
		effectiveFrom = s.cfg.From
	}

	params := &resend.SendEmailRequest{
		From:    effectiveFrom,
		To:      msg.To,
		Subject: msg.Subject,
		Text:    msg.TextBody,
		Html:    msg.HTMLBody,
	}

	var opts *resend.SendEmailOptions
	if key := strings.TrimSpace(msg.IdempotencyKey); key != "" {
		opts = &resend.SendEmailOptions{IdempotencyKey: key}
	}

	resp, err := s.client.Emails.SendWithOptions(ctx, params, opts)
	if err != nil {
		return "", classifyResendError(ctx, err)
	}
	if resp == nil {
		return "", nil
	}
	return resp.Id, nil
}

func classifyResendError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}

	var rateLimitErr *resend.RateLimitError
	if errors.As(err, &rateLimitErr) {
		baseErr := fmt.Errorf("resend rate limit (%s): %s", rateLimitErr.Name, rateLimitErr.Message)
		if delay := parseRetryAfter(rateLimitErr.RetryAfter); delay > 0 {
			return &RetryAfterError{
				RetryAfter: delay,
				Err:        baseErr,
			}
		}
		return baseErr
	}

	var apiErr *resend.ResendError
	if errors.As(err, &apiErr) {
		if apiErr.StatusCode >= 500 || apiErr.StatusCode == http.StatusRequestTimeout {
			return fmt.Errorf("resend api error (%d %s): %s", apiErr.StatusCode, apiErr.Name, apiErr.Message)
		}
		return fmt.Errorf("%w: resend api error (%d %s): %s", ErrPermanentDelivery, apiErr.StatusCode, apiErr.Name, apiErr.Message)
	}

	return fmt.Errorf("resend send failed: %w", err)
}

func parseRetryAfter(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(raw); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}
