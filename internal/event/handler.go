package event

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/Punith1117/ticket-forge/internal/auth"
	"github.com/Punith1117/ticket-forge/internal/httpresponse"
	"github.com/Punith1117/ticket-forge/internal/idempotency"
	"github.com/Punith1117/ticket-forge/internal/organizer"
)

type Handler struct {
	service          *Service
	organizerService *organizer.Service
	logger           *slog.Logger
}

func NewHandler(
	service *Service,
	organizerService *organizer.Service,
	logger *slog.Logger,
) *Handler {
	if logger == nil {
		logger = slog.Default()
	}

	return &Handler{
		service:          service,
		organizerService: organizerService,
		logger:           logger,
	}
}

func (h *Handler) RegisterRoutes(
	mux *http.ServeMux,
	authHandler *auth.Handler,
) {
	mux.HandleFunc(
		"GET /api/v1/events",
		h.ListPublicEvents,
	)
	mux.HandleFunc(
		"GET /api/v1/events/{id}",
		h.GetPublicEvent,
	)
	mux.HandleFunc(
		"GET /api/v1/events/{id}/ticket-categories",
		h.ListEventTicketCategories,
	)
	mux.HandleFunc(
		"GET /api/v1/events/{id}/availability",
		h.GetEventAvailability,
	)
	mux.HandleFunc(
		"GET /api/v1/me/events",
		authHandler.RequireAuth(h.ListMyEvents),
	)
	mux.HandleFunc(
		"GET /api/v1/me/events/{id}",
		authHandler.RequireAuth(h.GetMyEvent),
	)
	mux.HandleFunc(
		"POST /api/v1/events",
		authHandler.RequireAuth(h.CreateEvent),
	)
	mux.HandleFunc(
		"PATCH /api/v1/events/{id}/booking-status",
		authHandler.RequireAuth(h.UpdateBookingStatus),
	)
	mux.HandleFunc(
		"POST /api/v1/events/{id}/cancel",
		authHandler.RequireAuth(h.CancelEvent),
	)
	mux.HandleFunc(
		"GET /api/v1/events/{id}/cancellation-summary",
		authHandler.RequireAuth(h.GetCancellationSummary),
	)
}

func (h *Handler) getOrganizerProfileID(
	w http.ResponseWriter,
	r *http.Request,
	userID string,
) (string, bool) {
	profile, err := h.organizerService.GetProfileByUserID(
		r.Context(),
		userID,
	)
	if err != nil {
		if errors.Is(err, organizer.ErrProfileNotFound) {
			h.writeError(
				w,
				http.StatusNotFound,
				"ORGANIZER_PROFILE_NOT_FOUND",
				"Organizer profile not found.",
			)
			return "", false
		}

		h.logger.Error("failed to retrieve organizer profile",
			"user_id", userID,
			"error", err,
		)

		h.writeError(
			w,
			http.StatusInternalServerError,
			"INTERNAL_SERVER_ERROR",
			"An unexpected error occurred.",
		)
		return "", false
	}

	return profile.ID.String(), true
}

// @Summary Create an event
// @Description Creates an event and its ticket categories using an existing venue booking.
// @Description The total ticket category capacity must not exceed the venue capacity.
// @Tags Events
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param Idempotency-Key header string true "Unique idempotency key"
// @Param request body CreateEventRequest true "Event creation details"
// @Success 201 {object} CreateEventResponse
// @Failure 400 {object} httpresponse.ErrorResponse "Invalid request, JSON, or idempotency key"
// @Failure 401 {object} httpresponse.ErrorResponse "Authentication required"
// @Failure 404 {object} httpresponse.ErrorResponse "Organizer profile or venue booking not found"
// @Failure 409 {object} httpresponse.ErrorResponse "Venue booking unavailable, active event already exists, or idempotency key reused"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/events [post]
func (h *Handler) CreateEvent(w http.ResponseWriter, r *http.Request) {
	authUser, ok := auth.UserFromContext(r.Context())
	if !ok {
		h.writeError(
			w,
			http.StatusUnauthorized,
			"UNAUTHORIZED",
			"Authentication required.",
		)
		return
	}

	organizerProfileID, ok := h.getOrganizerProfileID(
		w,
		r,
		authUser.UserID,
	)
	if !ok {
		return
	}

	var req CreateEventRequest

	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&req); err != nil {
		h.writeError(
			w,
			http.StatusBadRequest,
			"INVALID_JSON",
			"Invalid request body.",
		)
		return
	}

	// Reject additional JSON values after the request object.
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		h.writeError(
			w,
			http.StatusBadRequest,
			"INVALID_JSON",
			"Invalid request body.",
		)
		return
	}

	idempotencyKey := r.Header.Get("Idempotency-Key")
	if idempotencyKey == "" {
		h.writeError(
			w,
			http.StatusBadRequest,
			"IDEMPOTENCY_KEY_REQUIRED",
			"Idempotency-Key header is required.",
		)
		return
	}

	response, err := h.service.Create(
		r.Context(),
		authUser.UserID,
		organizerProfileID,
		idempotencyKey,
		req,
	)
	if err != nil {
		if h.handleServiceError(w, err) {
			return
		}

		h.logger.Error("failed to create event",
			"user_id", authUser.UserID,
			"venue_booking_id", req.VenueBookingID,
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

	if err := httpresponse.WriteJSON(
		w,
		http.StatusCreated,
		response,
	); err != nil {
		h.logger.Error("failed to write create event response",
			"error", err,
		)
	}
}

// @Summary Update event booking status
// @Description Updates the booking status of an event owned by the authenticated organizer.
// @Description Booking status must be either "open" or "paused".
// @Tags Events
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path string true "Event ID"
// @Param request body UpdateBookingStatusRequest true "Booking status update"
// @Success 200 {object} UpdateBookingStatusResponse
// @Failure 400 {object} httpresponse.ErrorResponse "Invalid JSON or booking status"
// @Failure 401 {object} httpresponse.ErrorResponse "Authentication required"
// @Failure 404 {object} httpresponse.ErrorResponse "Organizer profile or event not found"
// @Failure 409 {object} httpresponse.ErrorResponse "Event is cancelled or has already ended"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/events/{id}/booking-status [patch]
func (h *Handler) UpdateBookingStatus(
	w http.ResponseWriter,
	r *http.Request,
) {
	authUser, ok := auth.UserFromContext(r.Context())
	if !ok {
		h.writeError(
			w,
			http.StatusUnauthorized,
			"UNAUTHORIZED",
			"Authentication required.",
		)
		return
	}

	organizerProfileID, ok := h.getOrganizerProfileID(
		w,
		r,
		authUser.UserID,
	)
	if !ok {
		return
	}

	var req UpdateBookingStatusRequest

	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(&req); err != nil {
		h.writeError(
			w,
			http.StatusBadRequest,
			"INVALID_JSON",
			"Invalid request body.",
		)
		return
	}

	// Reject additional JSON values after the request object.
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		h.writeError(
			w,
			http.StatusBadRequest,
			"INVALID_JSON",
			"Invalid request body.",
		)
		return
	}

	eventID := r.PathValue("id")

	response, err := h.service.UpdateBookingStatus(
		r.Context(),
		organizerProfileID,
		eventID,
		req,
	)
	if err != nil {
		if h.handleServiceError(w, err) {
			return
		}

		h.logger.Error("failed to update event booking status",
			"user_id", authUser.UserID,
			"event_id", eventID,
			"booking_status", req.BookingStatus,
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

	if err := httpresponse.WriteJSON(
		w,
		http.StatusOK,
		response,
	); err != nil {
		h.logger.Error("failed to write booking status response",
			"error", err,
		)
	}
}

// @Summary Cancel an event
// @Description Cancels an event owned by the authenticated organizer.
// @Description Cancellation triggers downstream reconciliation of affected bookings, reservations, and refunds.
// @Description The request body is optional. A cancellation reason may be provided.
// @Tags Events
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path string true "Event ID"
// @Param Idempotency-Key header string true "Unique idempotency key"
// @Param request body CancelEventRequest false "Optional cancellation details"
// @Success 200 {object} CancelEventResponse
// @Failure 400 {object} httpresponse.ErrorResponse "Invalid JSON or idempotency key"
// @Failure 401 {object} httpresponse.ErrorResponse "Authentication required"
// @Failure 404 {object} httpresponse.ErrorResponse "Organizer profile or event not found"
// @Failure 409 {object} httpresponse.ErrorResponse "Event already cancelled, event not active, event already ended, or idempotency key reused"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/events/{id}/cancel [post]
func (h *Handler) CancelEvent(w http.ResponseWriter, r *http.Request) {
	authUser, ok := auth.UserFromContext(r.Context())
	if !ok {
		h.writeError(
			w,
			http.StatusUnauthorized,
			"UNAUTHORIZED",
			"Authentication required.",
		)
		return
	}

	organizerProfileID, ok := h.getOrganizerProfileID(
		w,
		r,
		authUser.UserID,
	)
	if !ok {
		return
	}

	eventID := r.PathValue("id")

	var req CancelEventRequest
	if r.Body != nil && r.ContentLength > 0 {
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			h.writeError(
				w,
				http.StatusBadRequest,
				"INVALID_JSON",
				"Invalid request body.",
			)
			return
		}
	}

	idempotencyKey := r.Header.Get("Idempotency-Key")
	if idempotencyKey == "" {
		h.writeError(
			w,
			http.StatusBadRequest,
			"IDEMPOTENCY_KEY_REQUIRED",
			"Idempotency-Key header is required.",
		)
		return
	}

	response, err := h.service.Cancel(
		r.Context(),
		authUser.UserID,
		organizerProfileID,
		eventID,
		idempotencyKey,
		req,
	)
	if err != nil {
		if h.handleServiceError(w, err) {
			return
		}

		h.logger.Error("failed to cancel event",
			"user_id", authUser.UserID,
			"event_id", eventID,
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

	if err := httpresponse.WriteJSON(
		w,
		http.StatusOK,
		response,
	); err != nil {
		h.logger.Error("failed to write cancel event response",
			"error", err,
		)
	}
}

// @Summary Get event cancellation summary
// @Description Retrieves the cancellation and refund reconciliation summary for an event owned by the authenticated organizer.
// @Description Includes booking, reservation, and refund counts along with the total refunded amount.
// @Tags Events
// @Produce json
// @Security SessionCookie
// @Param id path string true "Event ID"
// @Success 200 {object} EventCancellationSummaryResponse
// @Failure 401 {object} httpresponse.ErrorResponse "Authentication required"
// @Failure 404 {object} httpresponse.ErrorResponse "Organizer profile or event not found"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/events/{id}/cancellation-summary [get]
func (h *Handler) GetCancellationSummary(w http.ResponseWriter, r *http.Request) {
	authUser, ok := auth.UserFromContext(r.Context())
	if !ok {
		h.writeError(
			w,
			http.StatusUnauthorized,
			"UNAUTHORIZED",
			"Authentication required.",
		)
		return
	}

	organizerProfileID, ok := h.getOrganizerProfileID(
		w,
		r,
		authUser.UserID,
	)
	if !ok {
		return
	}

	eventID := r.PathValue("id")

	response, err := h.service.GetCancellationSummary(
		r.Context(),
		organizerProfileID,
		eventID,
	)
	if err != nil {
		if h.handleServiceError(w, err) {
			return
		}

		h.logger.Error("failed to get event cancellation summary",
			"user_id", authUser.UserID,
			"event_id", eventID,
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

	if err := httpresponse.WriteJSON(
		w,
		http.StatusOK,
		response,
	); err != nil {
		h.logger.Error("failed to write cancellation summary response",
			"error", err,
		)
	}
}

func (h *Handler) handleServiceError(
	w http.ResponseWriter,
	err error,
) bool {
	var (
		status  int
		code    string
		message string
	)

	switch {
	case errors.Is(err, ErrInvalidRequest):
		status = http.StatusBadRequest
		code = "INVALID_EVENT_REQUEST"
		message = "Invalid event request."

	case errors.Is(err, ErrVenueBookingNotFound),
		errors.Is(err, ErrVenueBookingNotOwned):
		status = http.StatusNotFound
		code = "VENUE_BOOKING_NOT_FOUND"
		message = "Venue booking not found."

	case errors.Is(err, ErrVenueBookingUnavailable):
		status = http.StatusConflict
		code = "VENUE_BOOKING_UNAVAILABLE"
		message = "Venue booking is unavailable."

	case errors.Is(err, ErrActiveEventAlreadyExists):
		status = http.StatusConflict
		code = "ACTIVE_EVENT_ALREADY_EXISTS"
		message = "An active event already exists for this venue booking."

	case errors.Is(err, ErrTicketCapacityExceeded):
		status = http.StatusBadRequest
		code = "TICKET_CAPACITY_EXCEEDED"
		message = "Total ticket category capacity exceeds venue capacity."

	case errors.Is(err, ErrEventNotFound):
		status = http.StatusNotFound
		code = "EVENT_NOT_FOUND"
		message = "Event not found."

	case errors.Is(err, ErrEventNotActive):
		status = http.StatusConflict
		code = "EVENT_NOT_ACTIVE"
		message = "Cancelled events cannot be reopened."

	case errors.Is(err, ErrEventAlreadyCancelled):
		status = http.StatusConflict
		code = "EVENT_ALREADY_CANCELLED"
		message = "Event has already been cancelled."

	case errors.Is(err, ErrEventEnded):
		status = http.StatusConflict
		code = "EVENT_ENDED"
		message = "Event has already ended."

	case errors.Is(err, ErrInvalidBookingStatus):
		status = http.StatusBadRequest
		code = "INVALID_BOOKING_STATUS"
		message = "Booking status must be either 'open' or 'paused'."

	case errors.Is(err, idempotency.ErrInvalidRequest):
		status = http.StatusBadRequest
		code = "INVALID_IDEMPOTENCY_REQUEST"
		message = "Invalid idempotency request."

	case errors.Is(err, idempotency.ErrKeyReused):
		status = http.StatusConflict
		code = "IDEMPOTENCY_KEY_REUSED"
		message = "Idempotency key was already used with a different request."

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

func (h *Handler) writeJSON(w http.ResponseWriter, status int, data any) {
	if err := httpresponse.WriteJSON(w, status, data); err != nil {
		h.logger.Error("failed to write HTTP JSON response", "error", err)
	}
}

func parseOptionalEventTime(w http.ResponseWriter, r *http.Request, param string) (*time.Time, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get(param))
	if raw == "" {
		return nil, true
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		_ = httpresponse.WriteError(w, http.StatusBadRequest, "INVALID_TIMESTAMP", "Query parameter '"+param+"' must be a valid RFC3339 timestamp.")
		return nil, false
	}
	return &t, true
}

// @Summary Browse and search public events
// @Description Lists publicly discoverable active, unfinished events with optional search, location, date-range, and booking-status filters.
// @Tags Events
// @Produce json
// @Param q query string false "Search in event title or description"
// @Param city query string false "Filter by venue city (case-insensitive)"
// @Param venue_id query string false "Filter by venue ID"
// @Param organizer_id query string false "Filter by organizer profile ID"
// @Param starts_after query string false "Filter events starting at or after this RFC3339 timestamp"
// @Param starts_before query string false "Filter events starting at or before this RFC3339 timestamp"
// @Param booking_status query string false "Filter by booking status (open or paused)"
// @Param sort query string false "Sort order (starts_at_asc, starts_at_desc, created_at_desc)"
// @Success 200 {object} ListPublicEventsResponse
// @Failure 400 {object} httpresponse.ErrorResponse "Invalid filter or timestamp"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/events [get]
func (h *Handler) ListPublicEvents(w http.ResponseWriter, r *http.Request) {
	startsAfter, ok := parseOptionalEventTime(w, r, "starts_after")
	if !ok {
		return
	}
	startsBefore, ok := parseOptionalEventTime(w, r, "starts_before")
	if !ok {
		return
	}

	q := r.URL.Query()
	res, err := h.service.ListPublicEvents(r.Context(), PublicEventsFilter{
		Query:         q.Get("q"),
		City:          q.Get("city"),
		VenueID:       q.Get("venue_id"),
		OrganizerID:   q.Get("organizer_id"),
		StartsAfter:   startsAfter,
		StartsBefore:  startsBefore,
		BookingStatus: q.Get("booking_status"),
		Sort:          q.Get("sort"),
	})
	if err != nil {
		if h.handleServiceError(w, err) {
			return
		}
		h.logger.Error("failed to list public events", "error", err)
		h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
		return
	}

	h.writeJSON(w, http.StatusOK, res)
}

// @Summary Retrieve public event details
// @Description Returns public details for an active event.
// @Tags Events
// @Produce json
// @Param id path string true "Event ID"
// @Success 200 {object} GetPublicEventResponse
// @Failure 404 {object} httpresponse.ErrorResponse "Event not found"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/events/{id} [get]
func (h *Handler) GetPublicEvent(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	res, err := h.service.GetPublicEvent(r.Context(), eventID)
	if err != nil {
		if h.handleServiceError(w, err) {
			return
		}
		h.logger.Error("failed to get public event", "event_id", eventID, "error", err)
		h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
		return
	}

	h.writeJSON(w, http.StatusOK, res)
}

// @Summary List event ticket categories
// @Description Lists active ticket categories and their current inventory availability for a public event.
// @Tags Events
// @Produce json
// @Param id path string true "Event ID"
// @Success 200 {object} ListTicketCategoriesResponse
// @Failure 404 {object} httpresponse.ErrorResponse "Event not found"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/events/{id}/ticket-categories [get]
func (h *Handler) ListEventTicketCategories(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	res, err := h.service.ListEventTicketCategories(r.Context(), eventID)
	if err != nil {
		if h.handleServiceError(w, err) {
			return
		}
		h.logger.Error("failed to list event ticket categories", "event_id", eventID, "error", err)
		h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
		return
	}

	h.writeJSON(w, http.StatusOK, res)
}

// @Summary Retrieve event booking availability
// @Description Returns overall booking availability and aggregated ticket counts for a public event.
// @Tags Events
// @Produce json
// @Param id path string true "Event ID"
// @Success 200 {object} EventAvailabilityResponse
// @Failure 404 {object} httpresponse.ErrorResponse "Event not found"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/events/{id}/availability [get]
func (h *Handler) GetEventAvailability(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	res, err := h.service.GetEventAvailability(r.Context(), eventID)
	if err != nil {
		if h.handleServiceError(w, err) {
			return
		}
		h.logger.Error("failed to get event availability", "event_id", eventID, "error", err)
		h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
		return
	}

	h.writeJSON(w, http.StatusOK, res)
}

// @Summary List authenticated organizer's events
// @Description Lists all events created by the authenticated user's organizer profile.
// @Tags Events
// @Produce json
// @Security SessionCookie
// @Success 200 {object} ListMyEventsResponse
// @Failure 401 {object} httpresponse.ErrorResponse "Authentication required"
// @Failure 404 {object} httpresponse.ErrorResponse "Organizer profile not found"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/me/events [get]
func (h *Handler) ListMyEvents(w http.ResponseWriter, r *http.Request) {
	authUser, ok := auth.UserFromContext(r.Context())
	if !ok {
		h.writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}

	organizerProfileID, ok := h.getOrganizerProfileID(w, r, authUser.UserID)
	if !ok {
		return
	}

	res, err := h.service.ListOrganizerEvents(r.Context(), organizerProfileID)
	if err != nil {
		h.logger.Error("failed to list organizer events", "organizer_profile_id", organizerProfileID, "error", err)
		h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
		return
	}

	h.writeJSON(w, http.StatusOK, res)
}

// @Summary Retrieve authenticated organizer's event details
// @Description Returns event details and per-category inventory breakdown for an event owned by the authenticated organizer.
// @Tags Events
// @Produce json
// @Security SessionCookie
// @Param id path string true "Event ID"
// @Success 200 {object} MyEventDetailResponse
// @Failure 401 {object} httpresponse.ErrorResponse "Authentication required"
// @Failure 404 {object} httpresponse.ErrorResponse "Organizer profile or event not found"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/me/events/{id} [get]
func (h *Handler) GetMyEvent(w http.ResponseWriter, r *http.Request) {
	authUser, ok := auth.UserFromContext(r.Context())
	if !ok {
		h.writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}

	organizerProfileID, ok := h.getOrganizerProfileID(w, r, authUser.UserID)
	if !ok {
		return
	}

	eventID := r.PathValue("id")
	res, err := h.service.GetOrganizerEvent(r.Context(), organizerProfileID, eventID)
	if err != nil {
		if h.handleServiceError(w, err) {
			return
		}
		h.logger.Error("failed to get organizer event", "organizer_profile_id", organizerProfileID, "event_id", eventID, "error", err)
		h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
		return
	}

	h.writeJSON(w, http.StatusOK, res)
}
