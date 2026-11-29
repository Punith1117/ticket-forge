package payment

import (
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/Punith1117/ticket-forge/internal/auth"
	"github.com/Punith1117/ticket-forge/internal/httpresponse"
)

type Handler struct {
	service *Service
	logger  *slog.Logger
}

func NewHandler(service *Service, logger *slog.Logger) *Handler {
	if logger == nil {
		logger = slog.Default()
	}

	return &Handler{
		service: service,
		logger:  logger,
	}
}

func (h *Handler) RegisterRoutes(
	mux *http.ServeMux,
	authHandler *auth.Handler,
) {
	// Authenticated checkout route
	mux.HandleFunc(
		"POST /api/v1/reservations/{reservationID}/checkout",
		authHandler.RequireAuth(h.CreateCheckoutSession),
	)

	// Public signature-verified payment webhook route
	mux.HandleFunc("POST /api/v1/webhooks/payment", h.HandlePaymentWebhook)
}

// @Summary Create checkout session
// @Description Creates or reuses a payment-provider checkout session for the authenticated customer's reservation.
// @Description The reservation must still be held and unexpired, and the associated event must not be cancelled.
// @Tags Payments
// @Produce json
// @Security SessionCookie
// @Param reservationID path string true "Reservation ID"
// @Success 201 {object} CheckoutSessionResponse "Checkout session created"
// @Success 200 {object} CheckoutSessionResponse "Existing checkout session reused"
// @Failure 400 {object} httpresponse.ErrorResponse "Reservation ID required or free reservation not supported"
// @Failure 401 {object} httpresponse.ErrorResponse "Authentication required"
// @Failure 403 {object} httpresponse.ErrorResponse "Reservation does not belong to the customer"
// @Failure 404 {object} httpresponse.ErrorResponse "Reservation not found"
// @Failure 409 {object} httpresponse.ErrorResponse "Reservation not held, reservation expired, event cancelled, or checkout already in progress"
// @Failure 502 {object} httpresponse.ErrorResponse "Payment provider failed to create checkout session"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/reservations/{reservationID}/checkout [post]
func (h *Handler) CreateCheckoutSession(w http.ResponseWriter, r *http.Request) {
	authUser, ok := auth.UserFromContext(r.Context())
	if !ok {
		h.writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}

	reservationID := r.PathValue("reservationID")
	if reservationID == "" {
		h.writeError(w, http.StatusBadRequest, "RESERVATION_ID_REQUIRED", "Reservation ID is required.")
		return
	}

	resp, err := h.service.CreateCheckoutSession(r.Context(), authUser.UserID, reservationID)
	if err != nil {
		if h.handleCheckoutError(w, err) {
			return
		}

		h.logger.Error("failed to create checkout session",
			"user_id", authUser.UserID,
			"reservation_id", reservationID,
			"error", err,
		)
		h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
		return
	}

	statusCode := http.StatusCreated
	if resp.Reused {
		statusCode = http.StatusOK
	}

	if err := httpresponse.WriteJSON(w, statusCode, resp); err != nil {
		h.logger.Error("failed to write create checkout session response",
			"error", err,
		)
	}
}

// @Summary Handle payment provider webhook
// @Description Receives a payment-provider webhook, verifies its HMAC-SHA256 signature and timestamp, and processes the payment event.
// @Description The signature is computed over "<timestamp>.<raw_request_body>" using the configured webhook secret.
// @Description The timestamp must be within the configured tolerance window (5 minutes by default).
// @Description This endpoint is public and does not use session authentication.
// @Description The raw request body is limited to 64 KB.
// @Tags Payments
// @Accept json
// @Produce json
// @Param X-TicketForge-Signature header string true "HMAC-SHA256 signature (hex encoded)"
// @Param X-TicketForge-Timestamp header string true "Unix timestamp in seconds"
// @Success 200 {object} map[string]string "Webhook processed successfully"
// @Failure 400 {object} httpresponse.ErrorResponse "Stale timestamp, invalid payload, or payment amount/currency mismatch"
// @Failure 401 {object} httpresponse.ErrorResponse "Missing or invalid webhook signature"
// @Failure 404 {object} httpresponse.ErrorResponse "Payment attempt not found"
// @Failure 409 {object} httpresponse.ErrorResponse "Invalid payment state transition"
// @Failure 413 {object} httpresponse.ErrorResponse "Request body too large"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/webhooks/payment [post]
func (h *Handler) HandlePaymentWebhook(w http.ResponseWriter, r *http.Request) {
	// Max bounded request body: 64KB
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64*1024))
	if err != nil {
		h.writeError(w, http.StatusRequestEntityTooLarge, "REQUEST_BODY_TOO_LARGE", "Request body too large.")
		return
	}

	if err := h.service.ProcessWebhook(r.Context(), body, r.Header); err != nil {
		if h.handleWebhookError(w, err) {
			return
		}

		h.logger.Error("failed to process payment webhook", "error", err)
		h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error.")
		return
	}

	if err := httpresponse.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"}); err != nil {
		h.logger.Error("failed to write payment webhook response",
			"error", err,
		)
	}
}

func (h *Handler) handleCheckoutError(w http.ResponseWriter, err error) bool {
	var (
		status  int
		code    string
		message string
	)

	switch {
	case errors.Is(err, ErrReservationNotFound):
		status = http.StatusNotFound
		code = "RESERVATION_NOT_FOUND"
		message = "Reservation not found."
	case errors.Is(err, ErrReservationForbidden):
		status = http.StatusForbidden
		code = "RESERVATION_FORBIDDEN"
		message = "Reservation does not belong to customer."
	case errors.Is(err, ErrReservationNotHeld):
		status = http.StatusConflict
		code = "RESERVATION_NOT_HELD"
		message = "Reservation is not in held status."
	case errors.Is(err, ErrReservationExpired):
		status = http.StatusConflict
		code = "RESERVATION_EXPIRED"
		message = "Reservation has expired."
	case errors.Is(err, ErrEventCancelled):
		status = http.StatusConflict
		code = "EVENT_CANCELLED"
		message = "Event has been cancelled."
	case errors.Is(err, ErrFreeReservationNotSupported):
		status = http.StatusBadRequest
		code = "FREE_RESERVATION_NOT_SUPPORTED"
		message = "Free reservations cannot use payment checkout."
	case errors.Is(err, ErrCheckoutInProgress):
		status = http.StatusConflict
		code = "CHECKOUT_IN_PROGRESS"
		message = "Checkout session initialization is already in progress."
	case errors.Is(err, ErrProviderSessionFailed):
		status = http.StatusBadGateway
		code = "PROVIDER_SESSION_FAILED"
		message = "Failed to create checkout session with payment provider."
	default:
		return false
	}

	h.writeError(w, status, code, message)
	return true
}

func (h *Handler) handleWebhookError(w http.ResponseWriter, err error) bool {
	var (
		status  int
		code    string
		message string
	)

	switch {
	case errors.Is(err, ErrInvalidSignature):
		status = http.StatusUnauthorized
		code = "INVALID_WEBHOOK_SIGNATURE"
		message = "Invalid or missing webhook signature."
	case errors.Is(err, ErrStaleTimestamp):
		status = http.StatusBadRequest
		code = "STALE_WEBHOOK_TIMESTAMP"
		message = "Webhook timestamp outside acceptable window."
	case errors.Is(err, ErrInvalidPayload):
		status = http.StatusBadRequest
		code = "INVALID_WEBHOOK_PAYLOAD"
		message = "Invalid webhook payload."
	case errors.Is(err, ErrPaymentAttemptNotFound):
		status = http.StatusNotFound
		code = "PAYMENT_ATTEMPT_NOT_FOUND"
		message = "Payment attempt not found."
	case errors.Is(err, ErrAmountMismatch), errors.Is(err, ErrCurrencyMismatch):
		status = http.StatusBadRequest
		code = "PAYMENT_MISMATCH"
		message = "Amount or currency mismatch."
	case errors.Is(err, ErrInvalidStateTransition):
		status = http.StatusConflict
		code = "INVALID_PAYMENT_STATE_TRANSITION"
		message = "Invalid payment state transition."
	default:
		return false
	}

	h.writeError(w, status, code, message)
	return true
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
