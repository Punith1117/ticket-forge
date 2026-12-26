package auth_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Punith1117/ticket-forge/internal/auth"
)

func newWebTestMux(opts ...auth.Option) *http.ServeMux {
	// nil service guarantees GET and validation paths never invoke state-changing service methods.
	h := auth.NewHandler(nil, nil, false, opts...)
	mux := http.NewServeMux()
	h.RegisterWebRoutes(mux)
	return mux
}

func assertWebSecurityHeaders(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("expected Cache-Control: no-store, got %q", got)
	}
	if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("expected Referrer-Policy: no-referrer, got %q", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("expected X-Content-Type-Options: nosniff, got %q", got)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("expected text/html Content-Type, got %q", ct)
	}
}

func TestWebHandler_VerifyEmailPage(t *testing.T) {
	mux := newWebTestMux()

	t.Run("Valid token renders form with security headers and hidden input", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/verify-email?token=tok_abc123", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", rec.Code)
		}
		assertWebSecurityHeaders(t, rec)

		body := rec.Body.String()
		if !strings.Contains(body, `type="hidden" name="token" value="tok_abc123"`) {
			t.Error("expected hidden token input with token value")
		}
		if !strings.Contains(body, `action="/verify-email"`) {
			t.Error("expected form action /verify-email")
		}
	})

	t.Run("Missing token returns 400 HTML error page", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/verify-email", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d", rec.Code)
		}
		assertWebSecurityHeaders(t, rec)
		if !strings.Contains(rec.Body.String(), "Invalid verification link") {
			t.Error("expected invalid verification link message")
		}
	})
}

func TestWebHandler_ResetPasswordPage(t *testing.T) {
	mux := newWebTestMux()

	t.Run("Valid token renders form with security headers and hidden input", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/reset-password?token=rst_xyz789", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", rec.Code)
		}
		assertWebSecurityHeaders(t, rec)

		body := rec.Body.String()
		if !strings.Contains(body, `type="hidden" name="token" value="rst_xyz789"`) {
			t.Error("expected hidden token input with token value")
		}
		if !strings.Contains(body, `action="/reset-password"`) {
			t.Error("expected form action /reset-password")
		}
	})

	t.Run("Missing token returns 400 HTML error page", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/reset-password", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d", rec.Code)
		}
		assertWebSecurityHeaders(t, rec)
		if !strings.Contains(rec.Body.String(), "Invalid reset link") {
			t.Error("expected invalid reset link message")
		}
	})
}

func TestWebHandler_VerifyEmailSubmit_Validation(t *testing.T) {
	mux := newWebTestMux()

	t.Run("Mismatched passwords returns 400 and preserves token and display name", func(t *testing.T) {
		form := url.Values{
			"token":            {"tok_keep_me"},
			"display_name":     {"Alice"},
			"password":         {"correct-horse-battery"},
			"password_confirm": {"different-password-123"},
		}
		req := httptest.NewRequest(http.MethodPost, "/verify-email", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d", rec.Code)
		}
		assertWebSecurityHeaders(t, rec)

		body := rec.Body.String()
		if !strings.Contains(body, "Passwords do not match.") {
			t.Error("expected mismatch error message")
		}
		if !strings.Contains(body, `value="tok_keep_me"`) {
			t.Error("expected token to be preserved in re-rendered form")
		}
		if !strings.Contains(body, `value="Alice"`) {
			t.Error("expected display name to be preserved in re-rendered form")
		}
	})

	t.Run("Short password returns 400 and preserves token", func(t *testing.T) {
		form := url.Values{
			"token":            {"tok_short_pw"},
			"password":         {"short"},
			"password_confirm": {"short"},
		}
		req := httptest.NewRequest(http.MethodPost, "/verify-email", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d", rec.Code)
		}
		assertWebSecurityHeaders(t, rec)

		body := rec.Body.String()
		if !strings.Contains(body, "Password must be between 12 and 128 characters.") {
			t.Error("expected password length error message")
		}
		if !strings.Contains(body, `value="tok_short_pw"`) {
			t.Error("expected token to be preserved in re-rendered form")
		}
	})

	t.Run("Missing token returns 400 HTML error page", func(t *testing.T) {
		form := url.Values{
			"password":         {"valid-long-password-123"},
			"password_confirm": {"valid-long-password-123"},
		}
		req := httptest.NewRequest(http.MethodPost, "/verify-email", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d", rec.Code)
		}
		assertWebSecurityHeaders(t, rec)
	})
}

func TestWebHandler_ResetPasswordSubmit_Validation(t *testing.T) {
	mux := newWebTestMux()

	t.Run("Mismatched passwords returns 400 and preserves token", func(t *testing.T) {
		form := url.Values{
			"token":            {"rst_keep_me"},
			"password":         {"correct-horse-battery"},
			"password_confirm": {"different-password-123"},
		}
		req := httptest.NewRequest(http.MethodPost, "/reset-password", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d", rec.Code)
		}
		assertWebSecurityHeaders(t, rec)

		body := rec.Body.String()
		if !strings.Contains(body, "Passwords do not match.") {
			t.Error("expected mismatch error message")
		}
		if !strings.Contains(body, `value="rst_keep_me"`) {
			t.Error("expected token to be preserved in re-rendered form")
		}
	})

	t.Run("Short password returns 400 and preserves token", func(t *testing.T) {
		form := url.Values{
			"token":            {"rst_short_pw"},
			"password":         {"too-short"},
			"password_confirm": {"too-short"},
		}
		req := httptest.NewRequest(http.MethodPost, "/reset-password", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d", rec.Code)
		}
		assertWebSecurityHeaders(t, rec)

		body := rec.Body.String()
		if !strings.Contains(body, "Password must be between 12 and 128 characters.") {
			t.Error("expected password length error message")
		}
		if !strings.Contains(body, `value="rst_short_pw"`) {
			t.Error("expected token to be preserved in re-rendered form")
		}
	})

	t.Run("Missing token returns 400 HTML error page", func(t *testing.T) {
		form := url.Values{
			"password":         {"valid-long-password-123"},
			"password_confirm": {"valid-long-password-123"},
		}
		req := httptest.NewRequest(http.MethodPost, "/reset-password", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d", rec.Code)
		}
		assertWebSecurityHeaders(t, rec)
	})
}
