package venue

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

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

func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/venues", h.ListVenues)
	mux.HandleFunc("GET /api/v1/venues/{id}", h.GetVenue)
	mux.HandleFunc("GET /api/v1/venues/{id}/availability", h.GetVenueAvailability)
	mux.HandleFunc("GET /api/v1/venues/{id}/events", h.ListVenueEvents)
}

// @Summary Browse venues
// @Description Lists active platform-managed venues with optional city and search query filters.
// @Tags Venues
// @Produce json
// @Param city query string false "Filter by city (case-insensitive)"
// @Param q query string false "Search by venue name or city"
// @Success 200 {object} ListVenuesResponse
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/venues [get]
func (h *Handler) ListVenues(w http.ResponseWriter, r *http.Request) {
	city := r.URL.Query().Get("city")
	query := r.URL.Query().Get("q")

	res, err := h.service.ListVenues(r.Context(), city, query)
	if err != nil {
		h.logger.Error("failed to list venues", "error", err)
		h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
		return
	}

	h.writeJSON(w, http.StatusOK, res)
}

// @Summary Retrieve venue details
// @Description Returns public details for an active venue.
// @Tags Venues
// @Produce json
// @Param id path string true "Venue ID"
// @Success 200 {object} GetVenueResponse
// @Failure 400 {object} httpresponse.ErrorResponse "Invalid venue ID"
// @Failure 404 {object} httpresponse.ErrorResponse "Venue not found"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/venues/{id} [get]
func (h *Handler) GetVenue(w http.ResponseWriter, r *http.Request) {
	venueID := r.PathValue("id")
	res, err := h.service.GetVenue(r.Context(), venueID)
	if err != nil {
		h.handleVenueError(w, venueID, err)
		return
	}

	h.writeJSON(w, http.StatusOK, res)
}

// @Summary Retrieve venue availability
// @Description Returns booked and available booking slots for a venue within the requested time window (defaults to next 7 days, max 31 days).
// @Tags Venues
// @Produce json
// @Param id path string true "Venue ID"
// @Param from query string false "Window start (RFC3339 timestamp, defaults to now)"
// @Param to query string false "Window end (RFC3339 timestamp, defaults to from + 7 days)"
// @Success 200 {object} VenueAvailabilityResponse
// @Failure 400 {object} httpresponse.ErrorResponse "Invalid venue ID or availability window"
// @Failure 404 {object} httpresponse.ErrorResponse "Venue not found"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/venues/{id}/availability [get]
func (h *Handler) GetVenueAvailability(w http.ResponseWriter, r *http.Request) {
	venueID := r.PathValue("id")

	from, ok := parseOptionalTime(w, r, "from")
	if !ok {
		return
	}
	to, ok := parseOptionalTime(w, r, "to")
	if !ok {
		return
	}

	res, err := h.service.GetVenueAvailability(r.Context(), venueID, from, to)
	if err != nil {
		h.handleVenueError(w, venueID, err)
		return
	}

	h.writeJSON(w, http.StatusOK, res)
}

// @Summary List public events at a venue
// @Description Lists publicly discoverable active events scheduled at the specified venue.
// @Tags Venues
// @Produce json
// @Param id path string true "Venue ID"
// @Success 200 {object} ListVenueEventsResponse
// @Failure 400 {object} httpresponse.ErrorResponse "Invalid venue ID"
// @Failure 404 {object} httpresponse.ErrorResponse "Venue not found"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/venues/{id}/events [get]
func (h *Handler) ListVenueEvents(w http.ResponseWriter, r *http.Request) {
	venueID := r.PathValue("id")

	res, err := h.service.ListVenueEvents(r.Context(), venueID)
	if err != nil {
		h.handleVenueError(w, venueID, err)
		return
	}

	h.writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleVenueError(w http.ResponseWriter, venueID string, err error) {
	switch {
	case errors.Is(err, ErrInvalidVenueID):
		h.writeError(w, http.StatusBadRequest, "INVALID_VENUE_ID", "Invalid venue ID.")
	case errors.Is(err, ErrInvalidAvailabilityWindow):
		h.writeError(w, http.StatusBadRequest, "INVALID_AVAILABILITY_WINDOW", "Availability window must be positive and at most 31 days.")
	case errors.Is(err, ErrVenueNotFound):
		h.writeError(w, http.StatusNotFound, "VENUE_NOT_FOUND", "Venue not found.")
	default:
		h.logger.Error("venue request failed", "venue_id", venueID, "error", err)
		h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
	}
}

func parseOptionalTime(w http.ResponseWriter, r *http.Request, param string) (*time.Time, bool) {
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

func (h *Handler) writeJSON(w http.ResponseWriter, status int, data any) {
	if err := httpresponse.WriteJSON(w, status, data); err != nil {
		h.logger.Error("failed to write JSON response", "error", err)
	}
}

func (h *Handler) writeError(w http.ResponseWriter, status int, code, message string) {
	if err := httpresponse.WriteError(w, status, code, message); err != nil {
		h.logger.Error("failed to write error response", "error", err)
	}
}
