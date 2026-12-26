package auth

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Punith1117/ticket-forge/internal/httpresponse"
	"github.com/Punith1117/ticket-forge/internal/ratelimit"
	"github.com/Punith1117/ticket-forge/internal/security"
)

const maxRequestBodySize = 64 * 1024 // 64 KB

// Option configures a Handler.
type Option func(*Handler)

// WithRateLimiter configures the rate limiter and key deriver for the handler.
func WithRateLimiter(limiter ratelimit.Limiter, keyDeriver *ratelimit.KeyDeriver) Option {
	return func(h *Handler) {
		h.limiter = limiter
		h.keyDeriver = keyDeriver
	}
}

// WithIPExtractor configures the client IP extractor for the handler.
func WithIPExtractor(extractor *IPExtractor) Option {
	return func(h *Handler) {
		h.ipExtractor = extractor
	}
}

// Handler processes HTTP requests for user authentication and registration.
type Handler struct {
	service       *Service
	logger        *slog.Logger
	secureCookies bool
	limiter       ratelimit.Limiter
	keyDeriver    *ratelimit.KeyDeriver
	ipExtractor   *IPExtractor
	appReturnURL  string
}

// NewHandler constructs a new auth Handler.
func NewHandler(service *Service, logger *slog.Logger, secureCookies bool, opts ...Option) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	h := &Handler{
		service:       service,
		logger:        logger,
		secureCookies: secureCookies,
	}
	for _, opt := range opts {
		opt(h)
	}
	if h.ipExtractor == nil {
		h.ipExtractor, _ = NewIPExtractor(nil)
	}
	return h
}

// RegisterRoutes mounts auth endpoints onto the provided ServeMux.
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/auth/register", h.HandleRegister)
	mux.HandleFunc("POST /api/v1/auth/register/complete", h.HandleRegisterComplete)
	mux.HandleFunc("POST /api/v1/auth/login", h.HandleLogin)
	mux.HandleFunc("POST /api/v1/auth/logout", h.RequireAuth(h.HandleLogout))
	mux.HandleFunc("POST /api/v1/auth/password-reset/request", h.HandlePasswordResetRequest)
	mux.HandleFunc("POST /api/v1/auth/password-reset/complete", h.HandlePasswordResetComplete)
	mux.HandleFunc("GET /api/v1/me", h.RequireAuth(h.HandleMe))
}

func (h *Handler) writeJSON(
	w http.ResponseWriter,
	status int,
	data any,
) {
	if err := httpresponse.WriteJSON(w, status, data); err != nil {
		h.logger.Error("failed to write JSON response",
			"error", err,
		)
	}
}

func (h *Handler) writeError(
	w http.ResponseWriter,
	status int,
	code string,
	message string,
) {
	if err := httpresponse.WriteError(
		w,
		status,
		code,
		message,
	); err != nil {
		h.logger.Error("failed to write HTTP error response",
			"error", err,
		)
	}
}

// writeRateLimitError returns HTTP 429 Too Many Requests with a Retry-After header.
func (h *Handler) writeRateLimitError(
	w http.ResponseWriter,
	retryAfter time.Duration,
) {
	retrySeconds := int(math.Ceil(retryAfter.Seconds()))
	if retrySeconds < 1 {
		retrySeconds = 1
	}

	w.Header().Set("Retry-After", strconv.Itoa(retrySeconds))

	h.writeError(
		w,
		http.StatusTooManyRequests,
		"TOO_MANY_REQUESTS",
		"Rate limit exceeded.",
	)
}

func (h *Handler) clientIP(r *http.Request) string {
	if h.ipExtractor != nil {
		return h.ipExtractor.ClientIP(r)
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil {
		return host
	}
	return strings.Trim(strings.TrimSpace(r.RemoteAddr), "[]")
}

// decodeJSON reads and strictly decodes a JSON request body with size limiting.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(dst); err != nil {
		return err
	}

	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("request body must contain a single JSON object")
	}

	return nil
}

// @Summary Request account registration
// @Description Initiates email-based registration by sending a verification link when the email address is eligible.
// @Description Returns a generic response to avoid revealing whether an email address is already registered.
// @Tags Authentication
// @Accept json
// @Produce json
// @Param request body RegisterRequest true "Registration email"
// @Success 202 {object} RegisterResponse "Verification email request accepted"
// @Failure 400 {object} httpresponse.ErrorResponse "Invalid JSON or email address"
// @Failure 429 {object} httpresponse.ErrorResponse "Rate limit exceeded or registration cooldown active"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/auth/register [post]
func (h *Handler) HandleRegister(w http.ResponseWriter, r *http.Request) {
	var req RegisterRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid or malformed JSON payload.")
		return
	}

	normEmail, err := NormalizeEmail(req.Email)
	if err != nil {
		h.writeError(w, http.StatusBadRequest, "INVALID_EMAIL", "Invalid email address format.")
		return
	}

	// Rate limiting protections: evaluate both IP and email limits before generating tokens or challenge
	if h.limiter != nil && h.keyDeriver != nil {
		// 1. IP-based limit
		clientIP := h.clientIP(r)
		ipKey, err := h.keyDeriver.DeriveKey(PolicyRegisterIP.ID, ratelimit.DomainIP, clientIP)
		if err != nil {
			h.logger.Error("failed to derive register IP key", "error", err)
			h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
			return
		}

		ipRes, err := h.limiter.Allow(r.Context(), ipKey, PolicyRegisterIP)
		if err != nil {
			// Fail closed on database / infrastructure errors
			h.logger.Error("register IP rate limit evaluation failed", "error", err)
			h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
			return
		}
		if !ipRes.Allowed {
			h.writeRateLimitError(w, ipRes.RetryAfter)
			return
		}

		// 2. Normalized email limit
		emailKey, err := h.keyDeriver.DeriveKey(PolicyRegisterEmail.ID, ratelimit.DomainEmail, normEmail)
		if err != nil {
			h.logger.Error("failed to derive register email key", "error", err)
			h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
			return
		}

		emailRes, err := h.limiter.Allow(r.Context(), emailKey, PolicyRegisterEmail)
		if err != nil {
			// Fail closed on database / infrastructure errors
			h.logger.Error("register email rate limit evaluation failed", "error", err)
			h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
			return
		}
		if !emailRes.Allowed {
			h.writeRateLimitError(w, emailRes.RetryAfter)
			return
		}
	}

	// 3. Initiate challenge (enforces 60-second cooldown, user existence check, challenge + outbox insertion)
	err = h.service.RequestRegistration(r.Context(), normEmail)
	if err != nil {
		if errors.Is(err, ErrInvalidEmail) {
			h.writeError(
				w,
				http.StatusBadRequest,
				"INVALID_EMAIL",
				"Invalid email address format.",
			)
			return
		}

		if errors.Is(err, ErrCooldownActive) {
			h.writeError(
				w,
				http.StatusTooManyRequests,
				"REGISTRATION_COOLDOWN_ACTIVE",
				"Please wait before requesting another verification email.",
			)
			return
		}

		h.logger.Error("failed to process registration request",
			"error", err,
		)

		h.writeError(
			w,
			http.StatusInternalServerError,
			"INTERNAL_SERVER_ERROR",
			"An unexpected error occurred.",
		)
		return
	}

	h.writeJSON(w, http.StatusAccepted, RegisterResponse{
		Message: "If this email address is eligible for registration, a verification link has been sent.",
	})
}

// @Summary Complete account registration
// @Description Completes registration using the email verification token and creates the user's account.
// @Tags Authentication
// @Accept json
// @Produce json
// @Param request body RegisterCompleteRequest true "Verification token and account details"
// @Success 201 {object} RegisterCompleteResponse "Registration completed"
// @Failure 400 {object} httpresponse.ErrorResponse "Invalid request, verification token, expired or consumed token, or invalid password"
// @Failure 409 {object} httpresponse.ErrorResponse "Email address already registered"
// @Failure 429 {object} httpresponse.ErrorResponse "Rate limit exceeded"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/auth/register/complete [post]
func (h *Handler) HandleRegisterComplete(w http.ResponseWriter, r *http.Request) {
	var req RegisterCompleteRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid or malformed JSON payload.")
		return
	}

	rawToken := strings.TrimSpace(req.Token)
	if rawToken == "" {
		h.writeError(w, http.StatusBadRequest, "INVALID_TOKEN", "Invalid verification token.")
		return
	}

	// Rate limiting protections: evaluate IP and token identifier limits before Argon2id hashing or DB update
	if h.limiter != nil && h.keyDeriver != nil {
		// 1. IP-based limit
		clientIP := h.clientIP(r)
		ipKey, err := h.keyDeriver.DeriveKey(PolicyRegisterCompleteIP.ID, ratelimit.DomainIP, clientIP)
		if err != nil {
			h.logger.Error("failed to derive register complete IP key", "error", err)
			h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
			return
		}

		ipRes, err := h.limiter.Allow(r.Context(), ipKey, PolicyRegisterCompleteIP)
		if err != nil {
			// Fail closed on database / infrastructure errors
			h.logger.Error("register complete IP rate limit evaluation failed", "error", err)
			h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
			return
		}
		if !ipRes.Allowed {
			h.writeRateLimitError(w, ipRes.RetryAfter)
			return
		}

		// 2. Token identifier limit (SHA-256 hash input to key deriver; raw token is never persisted)
		tokenHash := security.HashToken(rawToken)
		tokenKey, err := h.keyDeriver.DeriveKey(PolicyRegisterCompleteToken.ID, ratelimit.DomainToken, tokenHash)
		if err != nil {
			h.logger.Error("failed to derive register complete token key", "error", err)
			h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
			return
		}

		tokenRes, err := h.limiter.Allow(r.Context(), tokenKey, PolicyRegisterCompleteToken)
		if err != nil {
			// Fail closed on database / infrastructure errors
			h.logger.Error("register complete token rate limit evaluation failed", "error", err)
			h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
			return
		}
		if !tokenRes.Allowed {
			h.writeRateLimitError(w, tokenRes.RetryAfter)
			return
		}
	}

	// 3. Complete registration
	user, err := h.service.CompleteRegistration(r.Context(), rawToken, req.Password, req.DisplayName)
	if err != nil {
		switch {
		case errors.Is(err, ErrInvalidToken):
			h.writeError(
				w,
				http.StatusBadRequest,
				"INVALID_TOKEN",
				"Invalid verification token.",
			)

		case errors.Is(err, ErrTokenExpired):
			h.writeError(
				w,
				http.StatusBadRequest,
				"TOKEN_EXPIRED",
				"Verification token has expired.",
			)

		case errors.Is(err, ErrTokenAlreadyConsumed):
			h.writeError(
				w,
				http.StatusBadRequest,
				"TOKEN_ALREADY_USED",
				"Verification token has already been used.",
			)

		case errors.Is(err, ErrInvalidPassword):
			h.writeError(
				w,
				http.StatusBadRequest,
				"INVALID_PASSWORD",
				"Password must be between 12 and 128 characters.",
			)

		case errors.Is(err, ErrEmailAlreadyRegistered):
			h.writeError(
				w,
				http.StatusConflict,
				"EMAIL_ALREADY_REGISTERED",
				"An account with this email address already exists.",
			)

		default:
			h.logger.Error("failed to complete registration",
				"error", err,
			)

			h.writeError(
				w,
				http.StatusInternalServerError,
				"INTERNAL_SERVER_ERROR",
				"An unexpected error occurred.",
			)
		}

		return
	}

	h.writeJSON(w, http.StatusCreated, RegisterCompleteResponse{
		Message: "Registration completed successfully.",
		User:    *user,
	})
}

// @Summary Log in
// @Description Authenticates a user using email and password.
// @Description On success, issues an HttpOnly session cookie with the configured Secure and SameSite attributes.
// @Tags Authentication
// @Accept json
// @Produce json
// @Param request body LoginRequest true "Login credentials"
// @Success 200 {object} LoginResponse "Login successful; session cookie issued"
// @Failure 400 {object} httpresponse.ErrorResponse "Invalid request, missing email, or missing password"
// @Failure 401 {object} httpresponse.ErrorResponse "Invalid email or password"
// @Failure 429 {object} httpresponse.ErrorResponse "Rate limit exceeded"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/auth/login [post]
func (h *Handler) HandleLogin(w http.ResponseWriter, r *http.Request) {
	var req LoginRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid or malformed JSON payload.")
		return
	}

	if req.Email == "" {
		h.writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Email is required.")
		return
	}
	if req.Password == "" {
		h.writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Password is required.")
		return
	}

	// 1. IP-based request limit (evaluated on EVERY login request before password verification)
	if h.limiter != nil && h.keyDeriver != nil {
		clientIP := h.clientIP(r)
		ipKey, err := h.keyDeriver.DeriveKey(PolicyLoginIP.ID, ratelimit.DomainIP, clientIP)
		if err != nil {
			h.logger.Error("failed to derive login IP key", "error", err)
			h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
			return
		}

		ipRes, err := h.limiter.Allow(r.Context(), ipKey, PolicyLoginIP)
		if err != nil {
			// Fail closed on database / infrastructure errors
			h.logger.Error("login IP rate limit evaluation failed", "error", err)
			h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
			return
		}
		if !ipRes.Allowed {
			h.writeRateLimitError(w, ipRes.RetryAfter)
			return
		}
	}

	// 2. Perform authentication attempt
	rawToken, info, err := h.service.Login(r.Context(), req.Email, req.Password)
	if err != nil {
		if errors.Is(err, ErrInvalidCredentials) {
			// Authentication failed. Evaluate email-based failed-attempt limit.
			if h.limiter != nil && h.keyDeriver != nil {
				normEmail, nErr := NormalizeEmail(req.Email)
				if nErr != nil {
					normEmail = strings.ToLower(strings.TrimSpace(req.Email))
				}
				emailKey, kErr := h.keyDeriver.DeriveKey(PolicyLoginEmailFailure.ID, ratelimit.DomainEmail, normEmail)
				if kErr != nil {
					h.logger.Error("failed to derive login email failure key", "error", kErr)
					h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
					return
				}

				failRes, fErr := h.limiter.Allow(r.Context(), emailKey, PolicyLoginEmailFailure)
				if fErr != nil {
					// Fail closed on database / infrastructure errors
					h.logger.Error("login email failure rate limit evaluation failed", "error", fErr)
					h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
					return
				}
				if !failRes.Allowed {
					// Bucket is depleted! Reject without consuming another failure token.
					h.writeRateLimitError(w, failRes.RetryAfter)
					return
				}
			}

			// Failure token was consumed within capacity; return generic credentials error
			h.writeError(
				w,
				http.StatusUnauthorized,
				"INVALID_CREDENTIALS",
				"Invalid email or password.",
			)
			return
		}

		h.logger.Error("login failed with internal error", "error", err)
		h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
		return
	}

	// 3. Successful authentication: issue session cookie (no failure token consumed)
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    rawToken,
		Path:     "/",
		HttpOnly: true,
		Secure:   h.secureCookies,
		SameSite: http.SameSiteLaxMode,
		Expires:  info.AbsoluteExpiresAt,
		MaxAge:   int(SessionAbsoluteLifetime.Seconds()),
	})

	h.writeJSON(w, http.StatusOK, LoginResponse{
		Message: "Login successful.",
	})
}

// @Summary Log out
// @Description Revokes the authenticated user's current session and clears the session cookie.
// @Tags Authentication
// @Produce json
// @Security SessionCookie
// @Success 200 {object} map[string]string "Logout successful"
// @Failure 401 {object} httpresponse.ErrorResponse "Authentication required or session invalid"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/auth/logout [post]
func (h *Handler) HandleLogout(w http.ResponseWriter, r *http.Request) {
	authUser, ok := UserFromContext(r.Context())
	if !ok {
		h.writeError(
			w,
			http.StatusUnauthorized,
			"UNAUTHORIZED",
			"Authentication required.",
		)
		return
	}

	if err := h.service.Logout(r.Context(), authUser.SessionID); err != nil {
		h.logger.Error("logout failed", slog.String("error", err.Error()))
		h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   h.secureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
	})

	h.writeJSON(w, http.StatusOK, struct {
		Message string `json:"message"`
	}{Message: "Logged out successfully."})
}

// @Summary Request password reset
// @Description Initiates an email-based password reset by sending a reset link when an account exists.
// @Description Returns a generic response regardless of account existence to prevent account enumeration.
// @Tags Authentication
// @Accept json
// @Produce json
// @Param request body PasswordResetRequest true "Account email address"
// @Success 202 {object} PasswordResetResponse "Password reset request accepted"
// @Failure 400 {object} httpresponse.ErrorResponse "Invalid JSON or email address"
// @Failure 429 {object} httpresponse.ErrorResponse "Rate limit exceeded"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/auth/password-reset/request [post]
func (h *Handler) HandlePasswordResetRequest(w http.ResponseWriter, r *http.Request) {
	var req PasswordResetRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid or malformed JSON payload.")
		return
	}

	normEmail, err := NormalizeEmail(req.Email)
	if err != nil {
		h.writeError(w, http.StatusBadRequest, "INVALID_EMAIL", "Invalid email address format.")
		return
	}

	// Rate limiting protections: evaluate both IP and email limits before DB lookup
	if h.limiter != nil && h.keyDeriver != nil {
		// 1. IP-based limit
		clientIP := h.clientIP(r)
		ipKey, err := h.keyDeriver.DeriveKey(PolicyPasswordResetIP.ID, ratelimit.DomainIP, clientIP)
		if err != nil {
			h.logger.Error("failed to derive password reset IP key", "error", err)
			h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
			return
		}

		ipRes, err := h.limiter.Allow(r.Context(), ipKey, PolicyPasswordResetIP)
		if err != nil {
			h.logger.Error("password reset IP rate limit evaluation failed", "error", err)
			h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
			return
		}
		if !ipRes.Allowed {
			h.writeRateLimitError(w, ipRes.RetryAfter)
			return
		}

		// 2. Normalized email limit
		emailKey, err := h.keyDeriver.DeriveKey(PolicyPasswordResetEmail.ID, ratelimit.DomainEmail, normEmail)
		if err != nil {
			h.logger.Error("failed to derive password reset email key", "error", err)
			h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
			return
		}

		emailRes, err := h.limiter.Allow(r.Context(), emailKey, PolicyPasswordResetEmail)
		if err != nil {
			h.logger.Error("password reset email rate limit evaluation failed", "error", err)
			h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
			return
		}
		if !emailRes.Allowed {
			h.writeRateLimitError(w, emailRes.RetryAfter)
			return
		}
	}

	// 3. Request password reset (cooldown enforcement, user check, challenge + outbox insertion)
	err = h.service.RequestPasswordReset(r.Context(), normEmail)
	if err != nil {
		if errors.Is(err, ErrInvalidEmail) {
			h.writeError(w, http.StatusBadRequest, "INVALID_EMAIL", "Invalid email address format.")
			return
		}
		if errors.Is(err, ErrCooldownActive) {
			// Per ADR-020: Return the generic response in cooldown situations to prevent account enumeration.
			h.writeJSON(w, http.StatusAccepted, PasswordResetResponse{
				Message: "If an account exists for this email address, a password reset link has been sent.",
			})
			return
		}
		h.logger.Error("failed to process password reset request", "error", err)
		h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
		return
	}

	h.writeJSON(w, http.StatusAccepted, PasswordResetResponse{
		Message: "If an account exists for this email address, a password reset link has been sent.",
	})
}

// @Summary Complete password reset
// @Description Resets the account password using a valid password-reset token.
// @Description The new password must be between 12 and 128 characters.
// @Tags Authentication
// @Accept json
// @Produce json
// @Param request body PasswordResetCompleteRequest true "Password reset token and new password"
// @Success 200 {object} PasswordResetCompleteResponse "Password reset completed"
// @Failure 400 {object} httpresponse.ErrorResponse "Invalid request, token, expired or consumed token, or invalid password"
// @Failure 429 {object} httpresponse.ErrorResponse "Rate limit exceeded"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/auth/password-reset/complete [post]
func (h *Handler) HandlePasswordResetComplete(w http.ResponseWriter, r *http.Request) {
	var req PasswordResetCompleteRequest
	if err := decodeJSON(w, r, &req); err != nil {
		h.writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid or malformed JSON payload.")
		return
	}

	rawToken := strings.TrimSpace(req.Token)
	if rawToken == "" {
		h.writeError(w, http.StatusBadRequest, "INVALID_TOKEN", "Invalid password reset token.")
		return
	}

	// Password strength is validated before rate limiting or DB access to avoid burning tokens on malformed requests
	if err := security.ValidatePasswordStrength(req.Password); err != nil {
		h.writeError(w, http.StatusBadRequest, "INVALID_PASSWORD", "Password must be between 12 and 128 characters.")
		return
	}

	// Rate limiting protections: evaluate IP and token identifier limits before Argon2id hashing or DB update
	if h.limiter != nil && h.keyDeriver != nil {
		// 1. IP-based limit
		clientIP := h.clientIP(r)
		ipKey, err := h.keyDeriver.DeriveKey(PolicyPasswordResetCompleteIP.ID, ratelimit.DomainIP, clientIP)
		if err != nil {
			h.logger.Error("failed to derive password reset complete IP key", "error", err)
			h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
			return
		}

		ipRes, err := h.limiter.Allow(r.Context(), ipKey, PolicyPasswordResetCompleteIP)
		if err != nil {
			h.logger.Error("password reset complete IP rate limit evaluation failed", "error", err)
			h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
			return
		}
		if !ipRes.Allowed {
			h.writeRateLimitError(w, ipRes.RetryAfter)
			return
		}

		// 2. Token identifier limit (SHA-256 hash input to key deriver)
		tokenHash := security.HashToken(rawToken)
		tokenKey, err := h.keyDeriver.DeriveKey(PolicyPasswordResetCompleteToken.ID, ratelimit.DomainToken, tokenHash)
		if err != nil {
			h.logger.Error("failed to derive password reset complete token key", "error", err)
			h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
			return
		}

		tokenRes, err := h.limiter.Allow(r.Context(), tokenKey, PolicyPasswordResetCompleteToken)
		if err != nil {
			h.logger.Error("password reset complete token rate limit evaluation failed", "error", err)
			h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
			return
		}
		if !tokenRes.Allowed {
			h.writeRateLimitError(w, tokenRes.RetryAfter)
			return
		}
	}

	// 3. Complete password reset
	err := h.service.CompletePasswordReset(r.Context(), rawToken, req.Password)
	if err != nil {
		switch {
		case errors.Is(err, ErrInvalidToken):
			h.writeError(
				w,
				http.StatusBadRequest,
				"INVALID_TOKEN",
				"Invalid password reset token.",
			)

		case errors.Is(err, ErrTokenExpired):
			h.writeError(
				w,
				http.StatusBadRequest,
				"TOKEN_EXPIRED",
				"Password reset token has expired.",
			)

		case errors.Is(err, ErrTokenAlreadyConsumed):
			h.writeError(
				w,
				http.StatusBadRequest,
				"TOKEN_ALREADY_USED",
				"Password reset token has already been used.",
			)

		case errors.Is(err, ErrInvalidPassword):
			h.writeError(
				w,
				http.StatusBadRequest,
				"INVALID_PASSWORD",
				"Password must be between 12 and 128 characters.",
			)

		default:
			h.logger.Error("failed to complete password reset",
				"error", err,
			)

			h.writeError(
				w,
				http.StatusInternalServerError,
				"INTERNAL_SERVER_ERROR",
				"An unexpected error occurred.",
			)
		}

		return
	}

	h.writeJSON(w, http.StatusOK, PasswordResetCompleteResponse{
		Message: "Password reset completed successfully. Please log in with your new password.",
	})
}

// @Summary Retrieve authenticated user details
// @Description Returns profile details for the currently authenticated user.
// @Tags Auth
// @Produce json
// @Security SessionCookie
// @Success 200 {object} MeResponse
// @Failure 401 {object} httpresponse.ErrorResponse "Authentication required"
// @Failure 404 {object} httpresponse.ErrorResponse "User not found"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/me [get]
func (h *Handler) HandleMe(w http.ResponseWriter, r *http.Request) {
	authUser, ok := UserFromContext(r.Context())
	if !ok {
		h.writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}

	user, err := h.service.GetMe(r.Context(), authUser.UserID)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			h.writeError(w, http.StatusNotFound, "USER_NOT_FOUND", "User not found.")
			return
		}
		h.logger.Error("failed to retrieve authenticated user", "user_id", authUser.UserID, "error", err)
		h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
		return
	}

	h.writeJSON(w, http.StatusOK, MeResponse{User: user})
}
