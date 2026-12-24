package email

import (
	"fmt"
	"os"
	"strings"
)

const (
	// ProviderSMTP uses SMTP (default; Mailpit in local development).
	ProviderSMTP = "smtp"
	// ProviderResend uses the Resend HTTP API via the official Go SDK.
	ProviderResend = "resend"
)

// NewSenderFromEnv builds the configured email Sender from environment variables.
// EMAIL_PROVIDER selects the transport: "smtp" (default) or "resend".
func NewSenderFromEnv() (sender Sender, provider string, defaultFrom string, err error) {
	provider = strings.ToLower(strings.TrimSpace(os.Getenv("EMAIL_PROVIDER")))
	if provider == "" {
		provider = ProviderSMTP
	}

	switch provider {
	case ProviderSMTP:
		cfg := SMTPConfigFromEnv()
		s, err := NewSMTPSender(cfg)
		if err != nil {
			return nil, provider, "", err
		}
		return s, provider, cfg.From, nil

	case ProviderResend:
		cfg := ResendConfigFromEnv()
		s, err := NewResendSender(cfg)
		if err != nil {
			return nil, provider, "", err
		}
		return s, provider, cfg.From, nil

	default:
		return nil, provider, "", fmt.Errorf("%w: unsupported EMAIL_PROVIDER %q (expected %q or %q)", ErrInvalidConfig, provider, ProviderSMTP, ProviderResend)
	}
}
