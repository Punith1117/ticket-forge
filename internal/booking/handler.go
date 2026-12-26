package booking

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/Punith1117/ticket-forge/internal/auth"
	"github.com/Punith1117/ticket-forge/internal/httpresponse"
	"github.com/Punith1117/ticket-forge/internal/idempotency"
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
	mux.HandleFunc(
		"POST /api/v1/events/{id}/reservations",
		authHandler.RequireAuth(h.CreateReservation),
	)
	mux.HandleFunc(
		"GET /api/v1/reservations/{id}",
		authHandler.RequireAuth(h.GetReservationStatus),
	)
	mux.HandleFunc(
		"GET /api/v1/me/reservations",
		authHandler.RequireAuth(h.ListMyReservations),
	)
	mux.HandleFunc(
		"GET /api/v1/me/bookings",
		authHandler.RequireAuth(h.ListMyBookings),
	)
	mux.HandleFunc(
		"GET /api/v1/bookings/{id}",
		authHandler.RequireAuth(h.GetBooking),
	)
}

// @Summary Create a reservation
// @Description Creates a reservation for tickets belonging to an event.
// @Description The reservation temporarily holds the requested inventory and expires if payment is not completed within the reservation window.
// @Tags Reservations
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path string true "Event ID"
// @Param Idempotency-Key header string true "Unique idempotency key"
// @Param request body CreateReservationRequest true "Reservation details"
// @Success 201 {object} CreateReservationResponse
// @Failure 400 {object} httpresponse.ErrorResponse "Invalid request, ticket category ID, quantity, or idempotency key"
// @Failure 401 {object} httpresponse.ErrorResponse "Authentication required"
// @Failure 404 {object} httpresponse.ErrorResponse "Ticket category unavailable"
// @Failure 409 {object} httpresponse.ErrorResponse "Event not bookable, event ended, insufficient inventory, or idempotency key reused"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/events/{id}/reservations [post]
func (h *Handler) CreateReservation(w http.ResponseWriter, r *http.Request) {
	authUser, ok := auth.UserFromContext(r.Context())
	if !ok {
		h.writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}

	eventID := r.PathValue("id")

	var req CreateReservationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body.")
		return
	}

	idempotencyKey := r.Header.Get("Idempotency-Key")
	if idempotencyKey == "" {
		h.writeError(w, http.StatusBadRequest, "IDEMPOTENCY_KEY_REQUIRED", "Idempotency-Key header is required.")
		return
	}

	response, err := h.service.CreateReservation(
		r.Context(),
		authUser.UserID,
		eventID,
		req,
		idempotencyKey,
	)
	if err != nil {
		if h.handleServiceError(w, err) {
			return
		}

		h.logger.Error("failed to create reservation",
			"user_id", authUser.UserID,
			"event_id", eventID,
			"ticket_category_id", req.TicketCategoryID,
			"error", err,
		)

		h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
		return
	}

	if err := httpresponse.WriteJSON(w, http.StatusCreated, response); err != nil {
		h.logger.Error("failed to write create reservation response",
			"error", err,
		)
	}
}

// @Summary Get reservation status
// @Description Retrieves the current reservation lifecycle status for the authenticated customer.
// @Description Includes reservation details and, when available, associated payment, booking, and refund information.
// @Description The outcome indicates the reservation's current lifecycle state, including pending, confirmed, expired, cancelled, and refund states.
// @Tags Reservations
// @Produce json
// @Security SessionCookie
// @Param id path string true "Reservation ID"
// @Success 200 {object} ReservationStatusResponse
// @Failure 400 {object} httpresponse.ErrorResponse "Invalid reservation ID"
// @Failure 401 {object} httpresponse.ErrorResponse "Authentication required"
// @Failure 404 {object} httpresponse.ErrorResponse "Reservation not found"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/reservations/{id} [get]
func (h *Handler) GetReservationStatus(w http.ResponseWriter, r *http.Request) {
	authUser, ok := auth.UserFromContext(r.Context())
	if !ok {
		h.writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}

	reservationID := r.PathValue("id")

	response, err := h.service.GetReservationStatus(
		r.Context(),
		authUser.UserID,
		reservationID,
	)
	if err != nil {
		if h.handleServiceError(w, err) {
			return
		}

		h.logger.Error("failed to get reservation status",
			"user_id", authUser.UserID,
			"reservation_id", reservationID,
			"error", err,
		)

		h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
		return
	}

	if err := httpresponse.WriteJSON(w, http.StatusOK, response); err != nil {
		h.logger.Error("failed to write reservation status response",
			"error", err,
		)
	}
}

func (h *Handler) handleServiceError(w http.ResponseWriter, err error) bool {
	var (
		status  int
		code    string
		message string
	)

	switch {
	case errors.Is(err, ErrMissingTicketCategoryID):
		status = http.StatusBadRequest
		code = "MISSING_TICKET_CATEGORY_ID"
		message = "ticket_category_id is required."

	case errors.Is(err, ErrInvalidEventID),
		errors.Is(err, ErrInvalidReservationID),
		errors.Is(err, ErrInvalidTicketCategoryID),
		errors.Is(err, ErrInvalidQuantity):
		status = http.StatusBadRequest
		code = "INVALID_RESERVATION_REQUEST"
		message = err.Error()

	case errors.Is(err, ErrReservationNotFound):
		status = http.StatusNotFound
		code = "RESERVATION_NOT_FOUND"
		message = "Reservation not found."

	case errors.Is(err, idempotency.ErrInvalidRequest):
		status = http.StatusBadRequest
		code = "INVALID_IDEMPOTENCY_REQUEST"
		message = "Invalid idempotency request."

	case errors.Is(err, idempotency.ErrKeyReused):
		status = http.StatusConflict
		code = "IDEMPOTENCY_KEY_REUSED"
		message = "Idempotency key was already used with a different request."

	case errors.Is(err, idempotency.ErrIncompleteRecord):
		return false

	case errors.Is(err, ErrEventEnded):
		status = http.StatusConflict
		code = "EVENT_ENDED"
		message = "Event has already ended."

	case errors.Is(err, ErrEventNotBookable):
		status = http.StatusConflict
		code = "EVENT_NOT_BOOKABLE"
		message = "Event is not currently accepting reservations."

	case errors.Is(err, ErrTicketCategoryUnavailable):
		status = http.StatusNotFound
		code = "TICKET_CATEGORY_UNAVAILABLE"
		message = "Ticket category is unavailable."

	case errors.Is(err, ErrInsufficientInventory):
		status = http.StatusConflict
		code = "INSUFFICIENT_INVENTORY"
		message = "Not enough tickets available."

	case errors.Is(err, ErrInventoryUnavailable):
		// This indicates an unexpected database/inventory consistency issue.
		return false

	case errors.Is(err, ErrInvalidBookingID):
		status = http.StatusBadRequest
		code = "INVALID_BOOKING_ID"
		message = "Invalid booking ID."

	case errors.Is(err, ErrBookingNotFound):
		status = http.StatusNotFound
		code = "BOOKING_NOT_FOUND"
		message = "Booking not found."

	case errors.Is(err, ErrInvalidBookingStatusFilter):
		status = http.StatusBadRequest
		code = "INVALID_STATUS_FILTER"
		message = "Status filter must be one of: confirmed, cancelled, all."

	default:
		return false
	}

	h.writeError(w, status, code, message)

	return true
}

// @Summary List authenticated user's reservations
// @Description Lists all ticket reservations created by the authenticated user.
// @Tags Reservations
// @Produce json
// @Security SessionCookie
// @Success 200 {object} ListMyReservationsResponse
// @Failure 401 {object} httpresponse.ErrorResponse "Authentication required"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/me/reservations [get]
func (h *Handler) ListMyReservations(w http.ResponseWriter, r *http.Request) {
	authUser, ok := auth.UserFromContext(r.Context())
	if !ok {
		h.writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}

	res, err := h.service.ListCustomerReservations(r.Context(), authUser.UserID)
	if err != nil {
		h.logger.Error("failed to list user reservations", "user_id", authUser.UserID, "error", err)
		h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
		return
	}

	if err := httpresponse.WriteJSON(w, http.StatusOK, res); err != nil {
		h.logger.Error("failed to write reservations response", "error", err)
	}
}

// @Summary List authenticated user's bookings
// @Description Lists bookings belonging to the authenticated user. Defaults to confirmed bookings.
// @Tags Bookings
// @Produce json
// @Security SessionCookie
// @Param status query string false "Filter by booking status (confirmed, cancelled, all)"
// @Success 200 {object} ListMyBookingsResponse
// @Failure 400 {object} httpresponse.ErrorResponse "Invalid status filter"
// @Failure 401 {object} httpresponse.ErrorResponse "Authentication required"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/me/bookings [get]
func (h *Handler) ListMyBookings(w http.ResponseWriter, r *http.Request) {
	authUser, ok := auth.UserFromContext(r.Context())
	if !ok {
		h.writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}

	res, err := h.service.ListCustomerBookings(r.Context(), authUser.UserID, r.URL.Query().Get("status"))
	if err != nil {
		if h.handleServiceError(w, err) {
			return
		}
		h.logger.Error("failed to list user bookings", "user_id", authUser.UserID, "error", err)
		h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
		return
	}

	if err := httpresponse.WriteJSON(w, http.StatusOK, res); err != nil {
		h.logger.Error("failed to write bookings response", "error", err)
	}
}

// @Summary Retrieve booking details
// @Description Retrieves a booking belonging to the authenticated user.
// @Tags Bookings
// @Produce json
// @Security SessionCookie
// @Param id path string true "Booking ID"
// @Success 200 {object} GetBookingResponse
// @Failure 400 {object} httpresponse.ErrorResponse "Invalid booking ID"
// @Failure 401 {object} httpresponse.ErrorResponse "Authentication required"
// @Failure 404 {object} httpresponse.ErrorResponse "Booking not found"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/bookings/{id} [get]
func (h *Handler) GetBooking(w http.ResponseWriter, r *http.Request) {
	authUser, ok := auth.UserFromContext(r.Context())
	if !ok {
		h.writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}

	bookingID := r.PathValue("id")
	res, err := h.service.GetCustomerBooking(r.Context(), authUser.UserID, bookingID)
	if err != nil {
		if h.handleServiceError(w, err) {
			return
		}
		h.logger.Error("failed to get booking", "user_id", authUser.UserID, "booking_id", bookingID, "error", err)
		h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
		return
	}

	if err := httpresponse.WriteJSON(w, http.StatusOK, res); err != nil {
		h.logger.Error("failed to write booking response", "error", err)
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
