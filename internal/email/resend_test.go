package email_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Punith1117/ticket-forge/internal/email"
)

type rewriteHostTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (t *rewriteHostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = t.target.Scheme
	clone.URL.Host = t.target.Host
	return t.base.RoundTrip(clone)
}

func newTestResendHTTPClient(t *testing.T, server *httptest.Server) *http.Client {
	t.Helper()
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("failed to parse test server URL: %v", err)
	}
	return &http.Client{
		Transport: &rewriteHostTransport{
			target: target,
			base:   server.Client().Transport,
		},
		Timeout: 5 * time.Second,
	}
}

func TestResendConfigValidate(t *testing.T) {
	tests := []struct {
		name    string
		cfg     email.ResendConfig
		wantErr bool
		errSub  string
	}{
		{
			name: "valid config",
			cfg: email.ResendConfig{
				APIKey:  "re_test_key",
				From:    "TicketForge <noreply@ticketforge.com>",
				Timeout: 10 * time.Second,
			},
			wantErr: false,
		},
		{
			name: "missing api key",
			cfg: email.ResendConfig{
				APIKey:  "   ",
				From:    "noreply@ticketforge.com",
				Timeout: 10 * time.Second,
			},
			wantErr: true,
			errSub:  "resend api key cannot be empty",
		},
		{
			name: "missing from",
			cfg: email.ResendConfig{
				APIKey:  "re_test_key",
				From:    "   ",
				Timeout: 10 * time.Second,
			},
			wantErr: true,
			errSub:  "from address cannot be empty",
		},
		{
			name: "from contains CRLF",
			cfg: email.ResendConfig{
				APIKey:  "re_test_key",
				From:    "noreply@ticketforge.com\r\nBcc: evil@example.com",
				Timeout: 10 * time.Second,
			},
			wantErr: true,
			errSub:  "from address contains newline characters",
		},
		{
			name: "invalid from format",
			cfg: email.ResendConfig{
				APIKey:  "re_test_key",
				From:    "not-an-email",
				Timeout: 10 * time.Second,
			},
			wantErr: true,
			errSub:  "invalid from address",
		},
		{
			name: "negative timeout",
			cfg: email.ResendConfig{
				APIKey:  "re_test_key",
				From:    "noreply@ticketforge.com",
				Timeout: -1 * time.Second,
			},
			wantErr: true,
			errSub:  "resend timeout must be positive",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.Validate()
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tt.errSub)
				}
				if !errors.Is(err, email.ErrInvalidConfig) {
					t.Errorf("expected ErrInvalidConfig, got: %v", err)
				}
				if !strings.Contains(err.Error(), tt.errSub) {
					t.Errorf("expected error to contain %q, got: %v", tt.errSub, err)
				}
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestResendConfigFromEnv(t *testing.T) {
	t.Run("prefers EMAIL_FROM", func(t *testing.T) {
		t.Setenv("RESEND_API_KEY", "re_env_key")
		t.Setenv("EMAIL_FROM", "TicketForge <noreply@example.com>")
		t.Setenv("SMTP_FROM", "fallback@example.com")
		t.Setenv("RESEND_TIMEOUT", "15s")

		cfg := email.ResendConfigFromEnv()
		if cfg.APIKey != "re_env_key" {
			t.Errorf("expected APIKey re_env_key, got %q", cfg.APIKey)
		}
		if cfg.From != "TicketForge <noreply@example.com>" {
			t.Errorf("expected EMAIL_FROM to win, got %q", cfg.From)
		}
		if cfg.Timeout != 15*time.Second {
			t.Errorf("expected timeout 15s, got %s", cfg.Timeout)
		}
	})

	t.Run("falls back to SMTP_FROM", func(t *testing.T) {
		t.Setenv("RESEND_API_KEY", "re_env_key")
		t.Setenv("EMAIL_FROM", "")
		t.Setenv("SMTP_FROM", "smtp-from@example.com")

		cfg := email.ResendConfigFromEnv()
		if cfg.From != "smtp-from@example.com" {
			t.Errorf("expected SMTP_FROM fallback, got %q", cfg.From)
		}
	})
}

func TestNewSenderFromEnv(t *testing.T) {
	t.Run("defaults to smtp", func(t *testing.T) {
		t.Setenv("EMAIL_PROVIDER", "")
		t.Setenv("SMTP_HOST", "127.0.0.1")
		t.Setenv("SMTP_PORT", "1025")
		t.Setenv("SMTP_FROM", "noreply@ticketforge.local")

		sender, provider, from, err := email.NewSenderFromEnv()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if sender == nil {
			t.Fatal("expected non-nil sender")
		}
		if provider != email.ProviderSMTP {
			t.Errorf("expected provider %q, got %q", email.ProviderSMTP, provider)
		}
		if from != "noreply@ticketforge.local" {
			t.Errorf("expected from noreply@ticketforge.local, got %q", from)
		}
	})

	t.Run("selects resend", func(t *testing.T) {
		t.Setenv("EMAIL_PROVIDER", "RESEND")
		t.Setenv("RESEND_API_KEY", "re_test_key")
		t.Setenv("EMAIL_FROM", "noreply@example.com")

		sender, provider, from, err := email.NewSenderFromEnv()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if sender == nil {
			t.Fatal("expected non-nil sender")
		}
		if provider != email.ProviderResend {
			t.Errorf("expected provider %q, got %q", email.ProviderResend, provider)
		}
		if from != "noreply@example.com" {
			t.Errorf("expected from noreply@example.com, got %q", from)
		}
	})

	t.Run("resend fails fast without API key", func(t *testing.T) {
		t.Setenv("EMAIL_PROVIDER", "resend")
		t.Setenv("RESEND_API_KEY", "")
		t.Setenv("EMAIL_FROM", "noreply@example.com")

		_, _, _, err := email.NewSenderFromEnv()
		if !errors.Is(err, email.ErrInvalidConfig) {
			t.Fatalf("expected ErrInvalidConfig, got: %v", err)
		}
	})

	t.Run("resend fails fast without from address", func(t *testing.T) {
		t.Setenv("EMAIL_PROVIDER", "resend")
		t.Setenv("RESEND_API_KEY", "re_test_key")
		t.Setenv("EMAIL_FROM", "")
		t.Setenv("SMTP_FROM", "")

		_, _, _, err := email.NewSenderFromEnv()
		if !errors.Is(err, email.ErrInvalidConfig) {
			t.Fatalf("expected ErrInvalidConfig, got: %v", err)
		}
	})

	t.Run("rejects unknown provider", func(t *testing.T) {
		t.Setenv("EMAIL_PROVIDER", "sendgrid")

		_, _, _, err := email.NewSenderFromEnv()
		if !errors.Is(err, email.ErrInvalidConfig) {
			t.Fatalf("expected ErrInvalidConfig, got: %v", err)
		}
	})
}

func TestResendSender_Send_Success(t *testing.T) {
	var (
		gotAuth           string
		gotIdempotencyKey string
		gotBody           map[string]any
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotIdempotencyKey = r.Header.Get("Idempotency-Key")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"msg_resend_123"}`))
	}))
	defer srv.Close()

	sender, err := email.NewResendSender(email.ResendConfig{
		APIKey:     "re_secret_123",
		From:       "TicketForge <noreply@example.com>",
		Timeout:    5 * time.Second,
		HTTPClient: newTestResendHTTPClient(t, srv),
	})
	if err != nil {
		t.Fatalf("failed to create ResendSender: %v", err)
	}

	msg := email.Message{
		To:             []string{"alice@example.com"},
		Subject:        "Verify your email",
		TextBody:       "Click here",
		HTMLBody:       "<p>Click here</p>",
		IdempotencyKey: "evt-uuid-123",
	}

	msgID, err := sender.Send(context.Background(), msg)
	if err != nil {
		t.Fatalf("Send returned unexpected error: %v", err)
	}
	if msgID != "msg_resend_123" {
		t.Errorf("expected message ID msg_resend_123, got %q", msgID)
	}
	if gotAuth != "Bearer re_secret_123" {
		t.Errorf("expected Authorization 'Bearer re_secret_123', got %q", gotAuth)
	}
	if gotIdempotencyKey != "evt-uuid-123" {
		t.Errorf("expected Idempotency-Key evt-uuid-123, got %q", gotIdempotencyKey)
	}
	if gotBody["from"] != "TicketForge <noreply@example.com>" {
		t.Errorf("unexpected from: %v", gotBody["from"])
	}
	if gotBody["subject"] != "Verify your email" {
		t.Errorf("unexpected subject: %v", gotBody["subject"])
	}
	if gotBody["text"] != "Click here" {
		t.Errorf("unexpected text: %v", gotBody["text"])
	}
	if gotBody["html"] != "<p>Click here</p>" {
		t.Errorf("unexpected html: %v", gotBody["html"])
	}
}

func TestResendSender_Send_ErrorClassification(t *testing.T) {
	tests := []struct {
		name           string
		status         int
		headers        map[string]string
		body           string
		wantPermanent  bool
		wantRetryAfter time.Duration
	}{
		{
			name:   "429 with Retry-After seconds",
			status: http.StatusTooManyRequests,
			headers: map[string]string{
				"Retry-After": "42",
			},
			body:           `{"name":"rate_limit_exceeded","message":"Too many requests"}`,
			wantPermanent:  false,
			wantRetryAfter: 42 * time.Second,
		},
		{
			name:           "429 without Retry-After falls back",
			status:         http.StatusTooManyRequests,
			body:           `{"name":"rate_limit_exceeded","message":"Too many requests"}`,
			wantPermanent:  false,
			wantRetryAfter: 0,
		},
		{
			name:          "500 is transient",
			status:        http.StatusInternalServerError,
			body:          `{"name":"internal_server_error","message":"boom"}`,
			wantPermanent: false,
		},
		{
			name:          "401 is permanent",
			status:        http.StatusUnauthorized,
			body:          `{"name":"restricted_api_key","message":"Invalid API key"}`,
			wantPermanent: true,
		},
		{
			name:          "403 is permanent",
			status:        http.StatusForbidden,
			body:          `{"name":"validation_error","message":"Domain not verified"}`,
			wantPermanent: true,
		},
		{
			name:          "422 is permanent",
			status:        http.StatusUnprocessableEntity,
			body:          `{"name":"validation_error","message":"Invalid recipient"}`,
			wantPermanent: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tt.headers {
					w.Header().Set(k, v)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()

			sender, err := email.NewResendSender(email.ResendConfig{
				APIKey:     "re_test_key",
				From:       "noreply@example.com",
				Timeout:    5 * time.Second,
				HTTPClient: newTestResendHTTPClient(t, srv),
			})
			if err != nil {
				t.Fatalf("failed to create ResendSender: %v", err)
			}

			_, sendErr := sender.Send(context.Background(), email.Message{
				To:       []string{"alice@example.com"},
				Subject:  "Test",
				TextBody: "Hello",
			})
			if sendErr == nil {
				t.Fatal("expected error, got nil")
			}

			gotPermanent := errors.Is(sendErr, email.ErrPermanentDelivery)
			if gotPermanent != tt.wantPermanent {
				t.Errorf("permanent = %v, want %v (err: %v)", gotPermanent, tt.wantPermanent, sendErr)
			}

			var retryAfterErr *email.RetryAfterError
			hasRetryAfter := errors.As(sendErr, &retryAfterErr)
			if tt.wantRetryAfter > 0 {
				if !hasRetryAfter {
					t.Fatalf("expected RetryAfterError, got %T: %v", sendErr, sendErr)
				}
				if retryAfterErr.RetryAfter != tt.wantRetryAfter {
					t.Errorf("RetryAfter = %s, want %s", retryAfterErr.RetryAfter, tt.wantRetryAfter)
				}
			} else if hasRetryAfter {
				t.Errorf("did not expect RetryAfterError, got %+v", retryAfterErr)
			}
		})
	}
}

func TestResendSender_Send_ContextCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(500 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	sender, err := email.NewResendSender(email.ResendConfig{
		APIKey:     "re_test_key",
		From:       "noreply@example.com",
		Timeout:    5 * time.Second,
		HTTPClient: newTestResendHTTPClient(t, srv),
	})
	if err != nil {
		t.Fatalf("failed to create ResendSender: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	_, err = sender.Send(ctx, email.Message{
		To:       []string{"alice@example.com"},
		Subject:  "Timeout",
		TextBody: "Hello",
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got: %v", err)
	}
}
