package auth

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Punith1117/ticket-forge/internal/ratelimit"
	"github.com/Punith1117/ticket-forge/internal/security"
)

//go:embed templates/*.html
var webTemplatesFS embed.FS

var webTemplates = template.Must(template.ParseFS(webTemplatesFS, "templates/*.html"))

// WithAppReturnURL configures an optional app deep link or return URL displayed
// on browser auth result pages (e.g. "ticketforge://login").
// Unsafe schemes such as javascript:, data:, vbscript:, and file: are ignored.
func WithAppReturnURL(rawURL string) Option {
	return func(h *Handler) {
		h.appReturnURL = sanitizeReturnURL(rawURL)
	}
}

func sanitizeReturnURL(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "javascript", "data", "vbscript", "file":
		return ""
	default:
		return trimmed
	}
}

// RegisterWebRoutes mounts the browser-facing HTML form routes for email
// verification and password reset onto the provided ServeMux.
func (h *Handler) RegisterWebRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /verify-email", h.HandleVerifyEmailPage)
	mux.HandleFunc("POST /verify-email", h.HandleVerifyEmailSubmit)
	mux.HandleFunc("GET /reset-password", h.HandleResetPasswordPage)
	mux.HandleFunc("POST /reset-password", h.HandleResetPasswordSubmit)
}

type verifyEmailPageData struct {
	Token       string
	DisplayName string
	Error       string
}

type resetPasswordPageData struct {
	Token string
	Error string
}

type resultPageData struct {
	IsSuccess bool
	Title     string
	Message   string
	ReturnURL string
}

func setWebSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func (h *Handler) renderWebTemplate(w http.ResponseWriter, status int, name string, data any) {
	setWebSecurityHeaders(w)

	var buf bytes.Buffer
	if err := webTemplates.ExecuteTemplate(&buf, name, data); err != nil {
		h.logger.Error("failed to render auth web template", "template", name, "error", err)
		http.Error(w, "An unexpected error occurred.", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func (h *Handler) renderWebResult(w http.ResponseWriter, status int, isSuccess bool, title, message string) {
	returnURL := ""
	if isSuccess {
		returnURL = h.appReturnURL
	}
	h.renderWebTemplate(w, status, "result.html", resultPageData{
		IsSuccess: isSuccess,
		Title:     title,
		Message:   message,
		ReturnURL: returnURL,
	})
}

func (h *Handler) renderWebRateLimit(w http.ResponseWriter, retryAfter time.Duration) {
	retrySeconds := int(math.Ceil(retryAfter.Seconds()))
	if retrySeconds < 1 {
		retrySeconds = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(retrySeconds))
	h.renderWebResult(
		w,
		http.StatusTooManyRequests,
		false,
		"Too many attempts",
		"Please wait a moment before trying again.",
	)
}

func (h *Handler) allowTokenAction(
	ctx context.Context,
	r *http.Request,
	rawToken string,
	ipPolicy ratelimit.Policy,
	tokenPolicy ratelimit.Policy,
) (bool, time.Duration, error) {
	if h.limiter == nil || h.keyDeriver == nil {
		return true, 0, nil
	}

	clientIP := h.clientIP(r)
	ipKey, err := h.keyDeriver.DeriveKey(ipPolicy.ID, ratelimit.DomainIP, clientIP)
	if err != nil {
		return false, 0, err
	}

	ipRes, err := h.limiter.Allow(ctx, ipKey, ipPolicy)
	if err != nil {
		return false, 0, err
	}
	if !ipRes.Allowed {
		return false, ipRes.RetryAfter, nil
	}

	tokenHash := security.HashToken(rawToken)
	tokenKey, err := h.keyDeriver.DeriveKey(tokenPolicy.ID, ratelimit.DomainToken, tokenHash)
	if err != nil {
		return false, 0, err
	}

	tokenRes, err := h.limiter.Allow(ctx, tokenKey, tokenPolicy)
	if err != nil {
		return false, 0, err
	}
	if !tokenRes.Allowed {
		return false, tokenRes.RetryAfter, nil
	}

	return true, 0, nil
}

// HandleVerifyEmailPage renders the account-creation form for a registration
// verification link. Per ADR-013, GET never consumes the token or mutates state.
func (h *Handler) HandleVerifyEmailPage(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	if token == "" {
		h.renderWebResult(
			w,
			http.StatusBadRequest,
			false,
			"Invalid verification link",
			"This verification link is missing a token. Please use the full link from your email.",
		)
		return
	}

	h.renderWebTemplate(w, http.StatusOK, "verify_email.html", verifyEmailPageData{
		Token: token,
	})
}

// HandleVerifyEmailSubmit processes the HTML form submission from /verify-email.
func (h *Handler) HandleVerifyEmailSubmit(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)
	if err := r.ParseForm(); err != nil {
		h.renderWebResult(
			w,
			http.StatusBadRequest,
			false,
			"Invalid request",
			"We could not read your form submission. Please try again.",
		)
		return
	}

	rawToken := strings.TrimSpace(r.FormValue("token"))
	if rawToken == "" {
		h.renderWebResult(
			w,
			http.StatusBadRequest,
			false,
			"Invalid verification token",
			"This verification link is missing a token. Please use the full link from your email.",
		)
		return
	}

	displayName := strings.TrimSpace(r.FormValue("display_name"))
	password := r.FormValue("password")
	passwordConfirm := r.FormValue("password_confirm")

	if password != passwordConfirm {
		h.renderWebTemplate(w, http.StatusBadRequest, "verify_email.html", verifyEmailPageData{
			Token:       rawToken,
			DisplayName: displayName,
			Error:       "Passwords do not match.",
		})
		return
	}

	if err := security.ValidatePasswordStrength(password); err != nil {
		h.renderWebTemplate(w, http.StatusBadRequest, "verify_email.html", verifyEmailPageData{
			Token:       rawToken,
			DisplayName: displayName,
			Error:       "Password must be between 12 and 128 characters.",
		})
		return
	}

	allowed, retryAfter, err := h.allowTokenAction(
		r.Context(),
		r,
		rawToken,
		PolicyRegisterCompleteIP,
		PolicyRegisterCompleteToken,
	)
	if err != nil {
		h.logger.Error("register complete web rate limit evaluation failed", "error", err)
		h.renderWebResult(
			w,
			http.StatusInternalServerError,
			false,
			"Something went wrong",
			"An unexpected error occurred. Please try again later.",
		)
		return
	}
	if !allowed {
		h.renderWebRateLimit(w, retryAfter)
		return
	}

	if _, err := h.service.CompleteRegistration(r.Context(), rawToken, password, displayName); err != nil {
		switch {
		case errors.Is(err, ErrInvalidPassword):
			h.renderWebTemplate(w, http.StatusBadRequest, "verify_email.html", verifyEmailPageData{
				Token:       rawToken,
				DisplayName: displayName,
				Error:       "Password must be between 12 and 128 characters.",
			})
		case errors.Is(err, ErrInvalidToken):
			h.renderWebResult(
				w,
				http.StatusBadRequest,
				false,
				"Invalid verification link",
				"This verification link is invalid. Please request a new verification email.",
			)
		case errors.Is(err, ErrTokenExpired):
			h.renderWebResult(
				w,
				http.StatusBadRequest,
				false,
				"Verification link expired",
				"This verification link has expired. Please request a new verification email.",
			)
		case errors.Is(err, ErrTokenAlreadyConsumed):
			h.renderWebResult(
				w,
				http.StatusBadRequest,
				false,
				"Link already used",
				"This verification link has already been used to create an account. You can sign in from the TicketForge app.",
			)
		case errors.Is(err, ErrEmailAlreadyRegistered):
			h.renderWebResult(
				w,
				http.StatusConflict,
				false,
				"Account already exists",
				"An account with this email address already exists. You can sign in from the TicketForge app.",
			)
		default:
			h.logger.Error("failed to complete registration via web form", "error", err)
			h.renderWebResult(
				w,
				http.StatusInternalServerError,
				false,
				"Something went wrong",
				"An unexpected error occurred. Please try again later.",
			)
		}
		return
	}

	h.renderWebResult(
		w,
		http.StatusOK,
		true,
		"Account created",
		"Your email has been verified and your TicketForge account is ready. You can now sign in with your credentials.",
	)
}

// HandleResetPasswordPage renders the password-reset form for a reset link.
// Per ADR-013, GET never consumes the token or mutates state.
func (h *Handler) HandleResetPasswordPage(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	if token == "" {
		h.renderWebResult(
			w,
			http.StatusBadRequest,
			false,
			"Invalid reset link",
			"This password reset link is missing a token. Please use the full link from your email.",
		)
		return
	}

	h.renderWebTemplate(w, http.StatusOK, "reset_password.html", resetPasswordPageData{
		Token: token,
	})
}

// HandleResetPasswordSubmit processes the HTML form submission from /reset-password.
func (h *Handler) HandleResetPasswordSubmit(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)
	if err := r.ParseForm(); err != nil {
		h.renderWebResult(
			w,
			http.StatusBadRequest,
			false,
			"Invalid request",
			"We could not read your form submission. Please try again.",
		)
		return
	}

	rawToken := strings.TrimSpace(r.FormValue("token"))
	if rawToken == "" {
		h.renderWebResult(
			w,
			http.StatusBadRequest,
			false,
			"Invalid reset token",
			"This password reset link is missing a token. Please use the full link from your email.",
		)
		return
	}

	password := r.FormValue("password")
	passwordConfirm := r.FormValue("password_confirm")

	// Validate confirmation and strength before rate limiting so typos do not burn token attempts.
	if password != passwordConfirm {
		h.renderWebTemplate(w, http.StatusBadRequest, "reset_password.html", resetPasswordPageData{
			Token: rawToken,
			Error: "Passwords do not match.",
		})
		return
	}

	if err := security.ValidatePasswordStrength(password); err != nil {
		h.renderWebTemplate(w, http.StatusBadRequest, "reset_password.html", resetPasswordPageData{
			Token: rawToken,
			Error: "Password must be between 12 and 128 characters.",
		})
		return
	}

	allowed, retryAfter, err := h.allowTokenAction(
		r.Context(),
		r,
		rawToken,
		PolicyPasswordResetCompleteIP,
		PolicyPasswordResetCompleteToken,
	)
	if err != nil {
		h.logger.Error("password reset complete web rate limit evaluation failed", "error", err)
		h.renderWebResult(
			w,
			http.StatusInternalServerError,
			false,
			"Something went wrong",
			"An unexpected error occurred. Please try again later.",
		)
		return
	}
	if !allowed {
		h.renderWebRateLimit(w, retryAfter)
		return
	}

	if err := h.service.CompletePasswordReset(r.Context(), rawToken, password); err != nil {
		switch {
		case errors.Is(err, ErrInvalidPassword):
			h.renderWebTemplate(w, http.StatusBadRequest, "reset_password.html", resetPasswordPageData{
				Token: rawToken,
				Error: "Password must be between 12 and 128 characters.",
			})
		case errors.Is(err, ErrInvalidToken):
			h.renderWebResult(
				w,
				http.StatusBadRequest,
				false,
				"Invalid reset link",
				"This password reset link is invalid. Please request a new password reset email.",
			)
		case errors.Is(err, ErrTokenExpired):
			h.renderWebResult(
				w,
				http.StatusBadRequest,
				false,
				"Reset link expired",
				"This password reset link has expired. Please request a new password reset email.",
			)
		case errors.Is(err, ErrTokenAlreadyConsumed):
			h.renderWebResult(
				w,
				http.StatusBadRequest,
				false,
				"Link already used",
				"This password reset link has already been used. Please request a new one if needed.",
			)
		default:
			h.logger.Error("failed to complete password reset via web form", "error", err)
			h.renderWebResult(
				w,
				http.StatusInternalServerError,
				false,
				"Something went wrong",
				"An unexpected error occurred. Please try again later.",
			)
		}
		return
	}

	h.renderWebResult(
		w,
		http.StatusOK,
		true,
		"Password updated",
		"Your password has been reset and existing sessions were signed out. You can now sign in with your new password.",
	)
}
