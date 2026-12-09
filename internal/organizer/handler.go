package organizer

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/Punith1117/ticket-forge/internal/auth"
	"github.com/Punith1117/ticket-forge/internal/database/sqlc"
	"github.com/Punith1117/ticket-forge/internal/httpresponse"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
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
		"POST /api/v1/organizer-profiles",
		authHandler.RequireAuth(h.CreateProfile),
	)
	mux.HandleFunc(
		"GET /api/v1/me/organizer-profile",
		authHandler.RequireAuth(h.GetMyProfile),
	)
	mux.HandleFunc(
		"GET /api/v1/organizers/{id}",
		h.GetPublicOrganizer,
	)
	mux.HandleFunc(
		"GET /api/v1/organizers/{id}/events",
		h.ListPublicOrganizerEvents,
	)
}

// @Summary Create or retrieve organizer profile
// @Description Creates an organizer profile for the authenticated user if one does not already exist.
// @Description If the profile already exists, returns the existing profile.
// @Tags Organizer
// @Produce json
// @Security SessionCookie
// @Success 201 {object} CreateProfileResponse "Organizer profile created"
// @Success 200 {object} CreateProfileResponse "Organizer profile already exists"
// @Failure 401 {object} httpresponse.ErrorResponse "Authentication required"
// @Failure 404 {object} httpresponse.ErrorResponse "User not found"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/organizer-profiles [post]
func (h *Handler) CreateProfile(w http.ResponseWriter, r *http.Request) {
	authUser, ok := auth.UserFromContext(r.Context())
	if !ok {
		h.writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}

	profile, created, err := h.service.CreateOrGetProfile(
		r.Context(),
		authUser.UserID,
	)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			h.writeError(w, http.StatusNotFound, "USER_NOT_FOUND", "User not found.")
			return
		}

		h.logger.Error("failed to create organizer profile",
			"user_id", authUser.UserID,
			"error", err,
		)
		h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
		return
	}

	status := http.StatusOK
	message := "Organizer profile already exists."

	if created {
		status = http.StatusCreated
		message = "Organizer profile created successfully."
	}

	if err := httpresponse.WriteJSON(w, status, CreateProfileResponse{
		Message: message,
		Profile: toProfileResponse(profile),
	}); err != nil {
		h.logger.Error("failed to write organizer profile response",
			"error", err,
		)
	}
}

// @Summary Retrieve authenticated user's organizer profile
// @Description Returns the organizer profile belonging to the authenticated user.
// @Tags Organizer
// @Produce json
// @Security SessionCookie
// @Success 200 {object} GetMyProfileResponse
// @Failure 401 {object} httpresponse.ErrorResponse "Authentication required"
// @Failure 404 {object} httpresponse.ErrorResponse "Organizer profile not found"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/me/organizer-profile [get]
func (h *Handler) GetMyProfile(w http.ResponseWriter, r *http.Request) {
	authUser, ok := auth.UserFromContext(r.Context())
	if !ok {
		h.writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Authentication required.")
		return
	}

	profile, err := h.service.GetProfileByUserID(r.Context(), authUser.UserID)
	if err != nil {
		if errors.Is(err, ErrProfileNotFound) {
			h.writeError(w, http.StatusNotFound, "ORGANIZER_PROFILE_NOT_FOUND", "Organizer profile not found.")
			return
		}
		h.logger.Error("failed to retrieve organizer profile", "user_id", authUser.UserID, "error", err)
		h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
		return
	}

	if err := httpresponse.WriteJSON(w, http.StatusOK, GetMyProfileResponse{
		Profile: toProfileResponse(profile),
	}); err != nil {
		h.logger.Error("failed to write organizer profile response", "error", err)
	}
}

// @Summary Retrieve public organizer details
// @Description Returns public details for an active organizer.
// @Tags Organizers
// @Produce json
// @Param id path string true "Organizer profile ID"
// @Success 200 {object} GetPublicOrganizerResponse
// @Failure 404 {object} httpresponse.ErrorResponse "Organizer not found"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/organizers/{id} [get]
func (h *Handler) GetPublicOrganizer(w http.ResponseWriter, r *http.Request) {
	orgID := r.PathValue("id")
	org, err := h.service.GetPublicOrganizer(r.Context(), orgID)
	if err != nil {
		if errors.Is(err, ErrProfileNotFound) {
			h.writeError(w, http.StatusNotFound, "ORGANIZER_NOT_FOUND", "Organizer not found.")
			return
		}
		h.logger.Error("failed to retrieve public organizer", "organizer_id", orgID, "error", err)
		h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
		return
	}

	if err := httpresponse.WriteJSON(w, http.StatusOK, GetPublicOrganizerResponse{
		Organizer: PublicOrganizerResponse{
			ID:          uuidString(org.ID),
			DisplayName: org.DisplayName,
			Status:      org.Status,
			CreatedAt:   org.CreatedAt.Time,
		},
	}); err != nil {
		h.logger.Error("failed to write public organizer response", "error", err)
	}
}

// @Summary List public events for an organizer
// @Description Lists publicly discoverable active events created by the specified organizer.
// @Tags Organizers
// @Produce json
// @Param id path string true "Organizer profile ID"
// @Success 200 {object} ListOrganizerEventsResponse
// @Failure 404 {object} httpresponse.ErrorResponse "Organizer not found"
// @Failure 500 {object} httpresponse.ErrorResponse "Internal server error"
// @Router /api/v1/organizers/{id}/events [get]
func (h *Handler) ListPublicOrganizerEvents(w http.ResponseWriter, r *http.Request) {
	orgID := r.PathValue("id")
	rows, err := h.service.ListPublicOrganizerEvents(r.Context(), orgID)
	if err != nil {
		if errors.Is(err, ErrProfileNotFound) {
			h.writeError(w, http.StatusNotFound, "ORGANIZER_NOT_FOUND", "Organizer not found.")
			return
		}
		h.logger.Error("failed to list organizer events", "organizer_id", orgID, "error", err)
		h.writeError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "An unexpected error occurred.")
		return
	}

	events := make([]OrganizerEventItem, 0, len(rows))
	for _, row := range rows {
		events = append(events, OrganizerEventItem{
			ID:            uuidString(row.ID),
			Title:         row.Title,
			Description:   row.Description,
			Status:        row.Status,
			BookingStatus: row.BookingStatus,
			StartsAt:      row.StartsAt.Time,
			EndsAt:        row.EndsAt.Time,
			Venue: OrganizerVenueSummary{
				ID:       uuidString(row.VenueID),
				Name:     row.VenueName,
				Slug:     row.VenueSlug,
				City:     row.VenueCity,
				State:    row.VenueState,
				Timezone: row.VenueTimezone,
			},
			CreatedAt: row.CreatedAt.Time,
			UpdatedAt: row.UpdatedAt.Time,
		})
	}

	if err := httpresponse.WriteJSON(w, http.StatusOK, ListOrganizerEventsResponse{
		OrganizerID: orgID,
		Events:      events,
	}); err != nil {
		h.logger.Error("failed to write organizer events response", "error", err)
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

func toProfileResponse(profile sqlc.OrganizerProfile) ProfileResponse {
	return ProfileResponse{
		ID:          uuidString(profile.ID),
		DisplayName: profile.DisplayName,
		Status:      profile.Status,
		CreatedAt:   profile.CreatedAt.Time,
	}
}

func uuidString(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}

	id, err := uuid.FromBytes(u.Bytes[:])
	if err != nil {
		return ""
	}

	return id.String()
}
