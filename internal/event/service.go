package event

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Punith1117/ticket-forge/internal/database/sqlc"
	"github.com/Punith1117/ticket-forge/internal/idempotency"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	createEventOperation = "event.create"
	cancelEventOperation = "event.cancel"

	eventStatusActive    = "active"
	eventStatusCancelled = "cancelled"
	bookingStatusOpen    = "open"
	bookingStatusPaused  = "paused"

	EventTypeEventCancellationRequested = "event.cancellation_requested"
)

type EventCancellationPayload struct {
	EventID            string    `json:"event_id"`
	OrganizerProfileID string    `json:"organizer_profile_id"`
	Reason             string    `json:"reason"`
	CancelledAt        time.Time `json:"cancelled_at"`
}

type Service struct {
	pool        *pgxpool.Pool
	repository  *Repository
	idempotency *idempotency.Service
}

func NewService(pool *pgxpool.Pool) (*Service, error) {
	if pool == nil {
		return nil, errors.New("event: database pool cannot be nil")
	}

	repository, err := NewRepository(pool)
	if err != nil {
		return nil, fmt.Errorf("event: failed to initialize repository: %w", err)
	}

	return &Service{
		pool:        pool,
		repository:  repository,
		idempotency: idempotency.NewService(),
	}, nil
}

// Create creates an event and its ticket categories atomically.
//
// userID scopes the idempotency record.
// organizerProfileID identifies the organizer who owns the venue booking.
func (s *Service) Create(
	ctx context.Context,
	userID string,
	organizerProfileID string,
	idempotencyKey string,
	req CreateEventRequest,
) (CreateEventResponse, error) {
	var response CreateEventResponse

	parsedUserID, err := uuid.Parse(userID)
	if err != nil {
		return response, fmt.Errorf("event: invalid user ID: %w", err)
	}

	parsedOrganizerID, err := uuid.Parse(organizerProfileID)
	if err != nil {
		return response, fmt.Errorf("event: invalid organizer profile ID: %w", err)
	}

	parsedBookingID, err := uuid.Parse(req.VenueBookingID)
	if err != nil {
		return response, ErrVenueBookingNotFound
	}

	organizerIDParam := pgtype.UUID{
		Bytes: parsedOrganizerID,
		Valid: true,
	}

	bookingIDParam := pgtype.UUID{
		Bytes: parsedBookingID,
		Valid: true,
	}

	if err := validateCreateEventRequest(&req); err != nil {
		return response, err
	}

	payload, err := json.Marshal(req)
	if err != nil {
		return response, fmt.Errorf("event: failed to encode request: %w", err)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return response, fmt.Errorf("event: failed to begin transaction: %w", err)
	}
	defer func() {
		_ = tx.Rollback(context.Background())
	}()

	execution, err := s.idempotency.Begin(ctx, tx, idempotency.Request{
		UserID:    parsedUserID.String(),
		Operation: createEventOperation,
		Key:       idempotencyKey,
		Payload:   payload,
	})
	if err != nil {
		return response, fmt.Errorf("event: failed to begin idempotent operation: %w", err)
	}

	// Return the original response for a successful replay.
	if execution.Replay != nil {
		if err := json.Unmarshal(execution.Replay.Body, &response); err != nil {
			return response, fmt.Errorf("event: failed to decode replay response: %w", err)
		}

		if err := tx.Rollback(ctx); err != nil {
			return CreateEventResponse{}, fmt.Errorf(
				"event: failed to close replay transaction: %w", err,
			)
		}

		return response, nil
	}

	// Lock the booking and verify that it belongs to this organizer.
	booking, err := s.repository.LockVenueBookingForOrganizer(
		ctx,
		tx,
		bookingIDParam,
		organizerIDParam,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return response, ErrVenueBookingNotFound
		}
		return response, err
	}

	if booking.Status != "active" || !booking.EndsAt.Valid || !time.Now().UTC().Before(booking.EndsAt.Time) {
		return response, ErrVenueBookingUnavailable
	}

	// The venue may have been deactivated after the booking was confirmed.
	// Existing active bookings remain valid for event creation.
	venueCapacity, err := s.repository.GetVenueCapacityForBooking(
		ctx,
		tx,
		bookingIDParam,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return response, ErrVenueBookingNotFound
		}
		return response, err
	}

	// Check whether this booking already has an active event.
	hasActiveEvent, err := s.repository.HasActiveEventForVenueBooking(
		ctx,
		tx,
		bookingIDParam,
	)
	if err != nil {
		return response, err
	}

	if hasActiveEvent {
		return response, ErrActiveEventAlreadyExists
	}

	// Ensure the requested ticket capacity does not exceed venue capacity.
	var totalCapacity int64
	for _, category := range req.TicketCategories {
		totalCapacity += int64(category.Capacity)
	}

	if totalCapacity > int64(venueCapacity) {
		return response, ErrTicketCapacityExceeded
	}

	createdEvent, err := s.repository.CreateEvent(
		ctx,
		tx,
		sqlc.CreateEventParams{
			OrganizerProfileID: organizerIDParam,
			VenueBookingID:     bookingIDParam,
			Title:              req.Title,
			Description:        req.Description,
			Status:             eventStatusActive,
			BookingStatus:      bookingStatusOpen,
		},
	)
	if err != nil {
		if isActiveEventUniqueViolation(err) {
			return response, ErrActiveEventAlreadyExists
		}
		return response, err
	}

	response = CreateEventResponse{
		Message: "Event created successfully",
		Event: EventResponse{
			ID:                 createdEvent.ID.String(),
			OrganizerProfileID: createdEvent.OrganizerProfileID.String(),
			VenueBookingID:     createdEvent.VenueBookingID.String(),
			Title:              createdEvent.Title,
			Description:        createdEvent.Description,
			Status:             createdEvent.Status,
			BookingStatus:      createdEvent.BookingStatus,
			CreatedAt:          createdEvent.CreatedAt.Time,
			UpdatedAt:          createdEvent.UpdatedAt.Time,
		},
		TicketCategories: make([]TicketCategoryResponse, 0, len(req.TicketCategories)),
	}

	for _, category := range req.TicketCategories {
		createdCategory, err := s.repository.CreateTicketCategory(
			ctx,
			tx,
			sqlc.CreateTicketCategoryParams{
				EventID:    createdEvent.ID,
				Name:       category.Name,
				PriceMinor: category.PriceMinor,
				Capacity:   category.Capacity,
			},
		)
		if err != nil {
			return CreateEventResponse{}, err
		}

		// Every ticket category must have an inventory record.
		if err := s.repository.CreateInventory(
			ctx,
			tx,
			createdCategory.ID,
		); err != nil {
			return CreateEventResponse{}, err
		}

		response.TicketCategories = append(
			response.TicketCategories,
			TicketCategoryResponse{
				ID:         createdCategory.ID.String(),
				EventID:    createdCategory.EventID.String(),
				Name:       createdCategory.Name,
				PriceMinor: createdCategory.PriceMinor,
				Currency:   createdCategory.Currency,
				Capacity:   createdCategory.Capacity,
				IsActive:   createdCategory.IsActive,
				CreatedAt:  createdCategory.CreatedAt.Time,
				UpdatedAt:  createdCategory.UpdatedAt.Time,
			},
		)
	}

	responseBody, err := json.Marshal(response)
	if err != nil {
		return CreateEventResponse{}, fmt.Errorf(
			"event: failed to encode event response: %w", err,
		)
	}

	if err := s.idempotency.Complete(
		ctx,
		tx,
		execution,
		201,
		responseBody,
	); err != nil {
		return CreateEventResponse{}, fmt.Errorf(
			"event: failed to complete idempotent operation: %w", err,
		)
	}

	if err := tx.Commit(ctx); err != nil {
		return CreateEventResponse{}, fmt.Errorf(
			"event: failed to commit event transaction: %w", err,
		)
	}

	return response, nil
}

// UpdateBookingStatus changes whether customers can make new
// bookings for an event.
func (s *Service) UpdateBookingStatus(
	ctx context.Context,
	organizerProfileID string,
	eventID string,
	req UpdateBookingStatusRequest,
) (UpdateBookingStatusResponse, error) {
	var response UpdateBookingStatusResponse

	organizerUUID, err := uuid.Parse(organizerProfileID)
	if err != nil {
		return response, fmt.Errorf(
			"event: invalid organizer profile ID: %w",
			err,
		)
	}

	eventUUID, err := uuid.Parse(eventID)
	if err != nil {
		return response, ErrEventNotFound
	}

	// Normalize and validate the requested status.
	req.BookingStatus = strings.TrimSpace(req.BookingStatus)

	if req.BookingStatus != bookingStatusOpen &&
		req.BookingStatus != bookingStatusPaused {
		return response, ErrInvalidBookingStatus
	}

	organizerIDParam := pgtype.UUID{
		Bytes: organizerUUID,
		Valid: true,
	}

	eventIDParam := pgtype.UUID{
		Bytes: eventUUID,
		Valid: true,
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return response, fmt.Errorf(
			"event: failed to begin booking status transaction: %w",
			err,
		)
	}
	defer func() {
		_ = tx.Rollback(context.Background())
	}()

	// Lock the event and verify that it belongs to this organizer.
	event, err := s.repository.LockActiveEventForOrganizer(
		ctx,
		tx,
		eventIDParam,
		organizerIDParam,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return response, ErrEventNotFound
		}

		return response, err
	}

	// Cancelled events must never be reopened.
	if event.Status != eventStatusActive {
		return response, ErrEventNotActive
	}

	// Completed events cannot have their booking status modified.
	if !event.VenueBookingEndsAt.Valid || !time.Now().UTC().Before(event.VenueBookingEndsAt.Time) {
		return response, ErrEventEnded
	}

	updatedEvent, err := s.repository.UpdateActiveEventBookingStatus(
		ctx,
		tx,
		eventIDParam,
		req.BookingStatus,
	)
	if err != nil {
		return response, err
	}

	response = UpdateBookingStatusResponse{
		Message: "Event booking status updated successfully",
		Event: EventResponse{
			ID:                 updatedEvent.ID.String(),
			OrganizerProfileID: updatedEvent.OrganizerProfileID.String(),
			VenueBookingID:     updatedEvent.VenueBookingID.String(),
			Title:              updatedEvent.Title,
			Description:        updatedEvent.Description,
			Status:             updatedEvent.Status,
			BookingStatus:      updatedEvent.BookingStatus,
			CreatedAt:          updatedEvent.CreatedAt.Time,
			UpdatedAt:          updatedEvent.UpdatedAt.Time,
		},
	}

	if err := tx.Commit(ctx); err != nil {
		return UpdateBookingStatusResponse{}, fmt.Errorf(
			"event: failed to commit booking status update: %w",
			err,
		)
	}

	return response, nil
}

// Cancel transitions an active event to 'cancelled' and enqueues an outbox event.
func (s *Service) Cancel(
	ctx context.Context,
	userID string,
	organizerProfileID string,
	eventID string,
	idempotencyKey string,
	req CancelEventRequest,
) (CancelEventResponse, error) {
	var response CancelEventResponse

	parsedUserID, err := uuid.Parse(userID)
	if err != nil {
		return response, fmt.Errorf("event: invalid user ID: %w", err)
	}

	parsedOrganizerID, err := uuid.Parse(organizerProfileID)
	if err != nil {
		return response, fmt.Errorf("event: invalid organizer profile ID: %w", err)
	}

	parsedEventID, err := uuid.Parse(eventID)
	if err != nil {
		return response, ErrEventNotFound
	}

	organizerIDParam := pgtype.UUID{Bytes: parsedOrganizerID, Valid: true}
	eventIDParam := pgtype.UUID{Bytes: parsedEventID, Valid: true}

	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "organizer_cancelled"
	}

	payload, err := json.Marshal(struct {
		EventID string `json:"event_id"`
		Reason  string `json:"reason"`
	}{
		EventID: eventID,
		Reason:  reason,
	})
	if err != nil {
		return response, fmt.Errorf("event: failed to encode request: %w", err)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return response, fmt.Errorf("event: failed to begin transaction: %w", err)
	}
	defer func() {
		_ = tx.Rollback(context.Background())
	}()

	execution, err := s.idempotency.Begin(ctx, tx, idempotency.Request{
		UserID:    parsedUserID.String(),
		Operation: cancelEventOperation,
		Key:       idempotencyKey,
		Payload:   payload,
	})
	if err != nil {
		return response, fmt.Errorf("event: failed to begin idempotent operation: %w", err)
	}

	// Return the original response for a successful replay.
	if execution.Replay != nil {
		if err := json.Unmarshal(execution.Replay.Body, &response); err != nil {
			return response, fmt.Errorf("event: failed to decode replay response: %w", err)
		}

		if err := tx.Rollback(ctx); err != nil {
			return CancelEventResponse{}, fmt.Errorf(
				"event: failed to close replay transaction: %w", err,
			)
		}

		return response, nil
	}

	// Lock the event and verify ownership
	lockedEvent, err := s.repository.LockActiveEventForOrganizer(
		ctx,
		tx,
		eventIDParam,
		organizerIDParam,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return response, ErrEventNotFound
		}
		return response, err
	}

	if lockedEvent.Status == eventStatusCancelled {
		return response, ErrEventAlreadyCancelled
	}
	if lockedEvent.Status != eventStatusActive {
		return response, ErrEventNotActive
	}
	if !lockedEvent.VenueBookingEndsAt.Valid || !time.Now().UTC().Before(lockedEvent.VenueBookingEndsAt.Time) {
		return response, ErrEventEnded
	}

	cancelledEvent, err := s.repository.CancelEvent(
		ctx,
		tx,
		sqlc.CancelEventParams{
			ID:                 eventIDParam,
			OrganizerProfileID: organizerIDParam,
		},
	)
	if err != nil {
		return response, err
	}

	// Enqueue outbox event for background processing
	outboxPayload, err := json.Marshal(EventCancellationPayload{
		EventID:            parsedEventID.String(),
		OrganizerProfileID: parsedOrganizerID.String(),
		Reason:             reason,
		CancelledAt:        cancelledEvent.UpdatedAt.Time,
	})
	if err != nil {
		return response, fmt.Errorf("event: failed to marshal cancellation payload: %w", err)
	}

	_, err = s.repository.InsertOutboxEvent(
		ctx,
		tx,
		sqlc.InsertOutboxEventParams{
			AggregateType: "event",
			AggregateID:   eventIDParam,
			EventType:     EventTypeEventCancellationRequested,
			Payload:       outboxPayload,
		},
	)
	if err != nil {
		return response, fmt.Errorf("event: failed to enqueue cancellation outbox event: %w", err)
	}

	response = CancelEventResponse{
		Message: "Event cancelled successfully",
		Event: EventResponse{
			ID:                 cancelledEvent.ID.String(),
			OrganizerProfileID: cancelledEvent.OrganizerProfileID.String(),
			VenueBookingID:     cancelledEvent.VenueBookingID.String(),
			Title:              cancelledEvent.Title,
			Description:        cancelledEvent.Description,
			Status:             cancelledEvent.Status,
			BookingStatus:      cancelledEvent.BookingStatus,
			CreatedAt:          cancelledEvent.CreatedAt.Time,
			UpdatedAt:          cancelledEvent.UpdatedAt.Time,
		},
	}

	responseBody, err := json.Marshal(response)
	if err != nil {
		return CancelEventResponse{}, fmt.Errorf(
			"event: failed to encode cancel response: %w", err,
		)
	}

	if err := s.idempotency.Complete(
		ctx,
		tx,
		execution,
		http.StatusOK,
		responseBody,
	); err != nil {
		return CancelEventResponse{}, fmt.Errorf(
			"event: failed to complete idempotent operation: %w", err,
		)
	}

	if err := tx.Commit(ctx); err != nil {
		return CancelEventResponse{}, fmt.Errorf(
			"event: failed to commit event cancellation: %w", err,
		)
	}

	return response, nil
}

// GetCancellationSummary returns the current cancellation and refund progress for an event.
func (s *Service) GetCancellationSummary(
	ctx context.Context,
	organizerProfileID string,
	eventID string,
) (EventCancellationSummaryResponse, error) {
	var response EventCancellationSummaryResponse

	parsedOrganizerID, err := uuid.Parse(organizerProfileID)
	if err != nil {
		return response, fmt.Errorf("event: invalid organizer profile ID: %w", err)
	}

	parsedEventID, err := uuid.Parse(eventID)
	if err != nil {
		return response, ErrEventNotFound
	}

	organizerIDParam := pgtype.UUID{Bytes: parsedOrganizerID, Valid: true}
	eventIDParam := pgtype.UUID{Bytes: parsedEventID, Valid: true}

	summary, err := s.repository.GetEventCancellationSummary(ctx, eventIDParam, organizerIDParam)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return response, ErrEventNotFound
		}
		return response, err
	}

	return EventCancellationSummaryResponse{
		EventID:                  uuid.UUID(summary.EventID.Bytes).String(),
		Status:                   summary.EventStatus,
		BookingStatus:            summary.BookingStatus,
		TotalBookings:            summary.TotalBookings,
		CancelledBookings:        summary.CancelledBookings,
		CancelledReservations:    summary.CancelledReservations,
		RefundsPending:           summary.RefundsPending,
		RefundsProcessing:        summary.RefundsProcessing,
		RefundsSucceeded:         summary.RefundsSucceeded,
		RefundsFailed:            summary.RefundsFailed,
		TotalRefundedAmountMinor: summary.TotalRefundedAmountMinor,
	}, nil
}

func validateCreateEventRequest(req *CreateEventRequest) error {
	req.Title = strings.TrimSpace(req.Title)
	req.Description = strings.TrimSpace(req.Description)

	if req.Title == "" || strings.TrimSpace(req.VenueBookingID) == "" {
		return ErrInvalidRequest
	}

	if len(req.TicketCategories) == 0 {
		return ErrInvalidRequest
	}

	for i := range req.TicketCategories {
		category := &req.TicketCategories[i]
		category.Name = strings.TrimSpace(category.Name)

		if category.Name == "" ||
			category.PriceMinor < 0 ||
			category.Capacity <= 0 {
			return ErrInvalidRequest
		}
	}

	return nil
}

func isActiveEventUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError

	return errors.As(err, &pgErr) &&
		pgErr.Code == "23505" &&
		pgErr.ConstraintName == "uq_events_active_venue_booking"
}

func (s *Service) ListPublicEvents(ctx context.Context, filter PublicEventsFilter) (ListPublicEventsResponse, error) {
	var params sqlc.ListPublicEventsParams

	if q := strings.TrimSpace(filter.Query); q != "" {
		params.Query = pgtype.Text{String: q, Valid: true}
	}
	if city := strings.TrimSpace(filter.City); city != "" {
		params.City = pgtype.Text{String: city, Valid: true}
	}
	if venueID := strings.TrimSpace(filter.VenueID); venueID != "" {
		parsed, err := uuid.Parse(venueID)
		if err != nil {
			return ListPublicEventsResponse{}, ErrInvalidRequest
		}
		params.VenueID = pgtype.UUID{Bytes: parsed, Valid: true}
	}
	if orgID := strings.TrimSpace(filter.OrganizerID); orgID != "" {
		parsed, err := uuid.Parse(orgID)
		if err != nil {
			return ListPublicEventsResponse{}, ErrInvalidRequest
		}
		params.OrganizerID = pgtype.UUID{Bytes: parsed, Valid: true}
	}
	if filter.StartsAfter != nil {
		params.StartsAfter = pgtype.Timestamptz{Time: filter.StartsAfter.UTC(), Valid: true}
	}
	if filter.StartsBefore != nil {
		params.StartsBefore = pgtype.Timestamptz{Time: filter.StartsBefore.UTC(), Valid: true}
	}
	if bs := strings.TrimSpace(filter.BookingStatus); bs != "" {
		if bs != bookingStatusOpen && bs != bookingStatusPaused {
			return ListPublicEventsResponse{}, ErrInvalidBookingStatus
		}
		params.BookingStatus = pgtype.Text{String: bs, Valid: true}
	}
	if sort := strings.TrimSpace(filter.Sort); sort != "" {
		switch sort {
		case "starts_at_asc", "starts_at_desc", "created_at_desc":
			params.Sort = pgtype.Text{String: sort, Valid: true}
		default:
			return ListPublicEventsResponse{}, ErrInvalidRequest
		}
	}

	rows, err := s.repository.ListPublicEvents(ctx, params)
	if err != nil {
		return ListPublicEventsResponse{}, fmt.Errorf("event: list public events: %w", err)
	}

	events := make([]PublicEventResponse, 0, len(rows))
	for _, r := range rows {
		events = append(events, PublicEventResponse{
			ID:            uuid.UUID(r.ID.Bytes).String(),
			Title:         r.Title,
			Description:   r.Description,
			Status:        r.Status,
			BookingStatus: r.BookingStatus,
			StartsAt:      r.StartsAt.Time,
			EndsAt:        r.EndsAt.Time,
			Venue: PublicEventVenueSummary{
				ID:       uuid.UUID(r.VenueID.Bytes).String(),
				Name:     r.VenueName,
				Slug:     r.VenueSlug,
				City:     r.VenueCity,
				State:    r.VenueState,
				Timezone: r.VenueTimezone,
			},
			Organizer: PublicEventOrganizerSummary{
				ID:          uuid.UUID(r.OrganizerID.Bytes).String(),
				DisplayName: r.OrganizerDisplayName,
			},
			CreatedAt: r.CreatedAt.Time,
			UpdatedAt: r.UpdatedAt.Time,
		})
	}

	return ListPublicEventsResponse{Events: events}, nil
}

func (s *Service) GetPublicEvent(ctx context.Context, eventID string) (GetPublicEventResponse, error) {
	parsedID, err := uuid.Parse(strings.TrimSpace(eventID))
	if err != nil {
		return GetPublicEventResponse{}, ErrEventNotFound
	}

	r, err := s.repository.GetPublicEventByID(ctx, pgtype.UUID{Bytes: parsedID, Valid: true})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return GetPublicEventResponse{}, ErrEventNotFound
		}
		return GetPublicEventResponse{}, fmt.Errorf("event: get public event: %w", err)
	}

	return GetPublicEventResponse{
		Event: PublicEventResponse{
			ID:            uuid.UUID(r.ID.Bytes).String(),
			Title:         r.Title,
			Description:   r.Description,
			Status:        r.Status,
			BookingStatus: r.BookingStatus,
			StartsAt:      r.StartsAt.Time,
			EndsAt:        r.EndsAt.Time,
			Venue: PublicEventVenueSummary{
				ID:            uuid.UUID(r.VenueID.Bytes).String(),
				Name:          r.VenueName,
				Slug:          r.VenueSlug,
				StreetAddress: r.VenueStreetAddress,
				City:          r.VenueCity,
				State:         r.VenueState,
				PostalCode:    r.VenuePostalCode,
				Timezone:      r.VenueTimezone,
			},
			Organizer: PublicEventOrganizerSummary{
				ID:          uuid.UUID(r.OrganizerID.Bytes).String(),
				DisplayName: r.OrganizerDisplayName,
			},
			CreatedAt: r.CreatedAt.Time,
			UpdatedAt: r.UpdatedAt.Time,
		},
	}, nil
}

func (s *Service) ListEventTicketCategories(ctx context.Context, eventID string) (ListTicketCategoriesResponse, error) {
	parsedID, err := uuid.Parse(strings.TrimSpace(eventID))
	if err != nil {
		return ListTicketCategoriesResponse{}, ErrEventNotFound
	}

	eventPGID := pgtype.UUID{Bytes: parsedID, Valid: true}
	if _, err := s.repository.GetPublicEventByID(ctx, eventPGID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ListTicketCategoriesResponse{}, ErrEventNotFound
		}
		return ListTicketCategoriesResponse{}, fmt.Errorf("event: verify event for ticket categories: %w", err)
	}

	rows, err := s.repository.ListEventTicketCategoriesWithAvailability(ctx, eventPGID)
	if err != nil {
		return ListTicketCategoriesResponse{}, fmt.Errorf("event: list ticket categories: %w", err)
	}

	categories := make([]TicketCategoryAvailabilityResponse, 0, len(rows))
	for _, tc := range rows {
		categories = append(categories, TicketCategoryAvailabilityResponse{
			ID:                uuid.UUID(tc.ID.Bytes).String(),
			EventID:           uuid.UUID(tc.EventID.Bytes).String(),
			Name:              tc.Name,
			PriceMinor:        tc.PriceMinor,
			Currency:          tc.Currency,
			Capacity:          tc.Capacity,
			ReservedQuantity:  tc.ReservedQuantity,
			SoldQuantity:      tc.SoldQuantity,
			AvailableQuantity: tc.AvailableQuantity,
			IsActive:          tc.IsActive,
			CreatedAt:         tc.CreatedAt.Time,
			UpdatedAt:         tc.UpdatedAt.Time,
		})
	}

	return ListTicketCategoriesResponse{
		EventID:          parsedID.String(),
		TicketCategories: categories,
	}, nil
}

func (s *Service) GetEventAvailability(ctx context.Context, eventID string) (EventAvailabilityResponse, error) {
	parsedID, err := uuid.Parse(strings.TrimSpace(eventID))
	if err != nil {
		return EventAvailabilityResponse{}, ErrEventNotFound
	}

	summary, err := s.repository.GetEventAvailabilitySummary(ctx, pgtype.UUID{Bytes: parsedID, Valid: true})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return EventAvailabilityResponse{}, ErrEventNotFound
		}
		return EventAvailabilityResponse{}, fmt.Errorf("event: get event availability: %w", err)
	}

	effective := "available"
	isBookable := true

	switch {
	case !summary.EndsAt.Time.After(time.Now()):
		effective = "ended"
		isBookable = false
	case summary.BookingStatus == bookingStatusPaused:
		effective = "paused"
		isBookable = false
	case summary.TotalAvailable <= 0:
		effective = "sold_out"
		isBookable = false
	}

	return EventAvailabilityResponse{
		EventID:               uuid.UUID(summary.EventID.Bytes).String(),
		Status:                summary.Status,
		BookingStatus:         summary.BookingStatus,
		EffectiveAvailability: effective,
		IsBookable:            isBookable,
		TotalCapacity:         summary.TotalCapacity,
		TotalReserved:         summary.TotalReserved,
		TotalSold:             summary.TotalSold,
		TotalAvailable:        summary.TotalAvailable,
	}, nil
}

func (s *Service) ListOrganizerEvents(ctx context.Context, organizerProfileID string) (ListMyEventsResponse, error) {
	parsedOrgID, err := uuid.Parse(strings.TrimSpace(organizerProfileID))
	if err != nil {
		return ListMyEventsResponse{}, fmt.Errorf("event: invalid organizer profile ID: %w", err)
	}

	rows, err := s.repository.ListEventsByOrganizerProfile(ctx, pgtype.UUID{Bytes: parsedOrgID, Valid: true})
	if err != nil {
		return ListMyEventsResponse{}, fmt.Errorf("event: list organizer events: %w", err)
	}

	events := make([]MyEventSummary, 0, len(rows))
	for _, r := range rows {
		events = append(events, MyEventSummary{
			ID:                 uuid.UUID(r.ID.Bytes).String(),
			OrganizerProfileID: uuid.UUID(r.OrganizerProfileID.Bytes).String(),
			VenueBookingID:     uuid.UUID(r.VenueBookingID.Bytes).String(),
			VenueID:            uuid.UUID(r.VenueID.Bytes).String(),
			VenueName:          r.VenueName,
			VenueCity:          r.VenueCity,
			Title:              r.Title,
			Description:        r.Description,
			Status:             r.Status,
			BookingStatus:      r.BookingStatus,
			StartsAt:           r.StartsAt.Time,
			EndsAt:             r.EndsAt.Time,
			CreatedAt:          r.CreatedAt.Time,
			UpdatedAt:          r.UpdatedAt.Time,
		})
	}

	return ListMyEventsResponse{Events: events}, nil
}

func (s *Service) GetOrganizerEvent(ctx context.Context, organizerProfileID, eventID string) (MyEventDetailResponse, error) {
	parsedOrgID, err := uuid.Parse(strings.TrimSpace(organizerProfileID))
	if err != nil {
		return MyEventDetailResponse{}, fmt.Errorf("event: invalid organizer profile ID: %w", err)
	}
	parsedEventID, err := uuid.Parse(strings.TrimSpace(eventID))
	if err != nil {
		return MyEventDetailResponse{}, ErrEventNotFound
	}

	eventPGID := pgtype.UUID{Bytes: parsedEventID, Valid: true}
	orgPGID := pgtype.UUID{Bytes: parsedOrgID, Valid: true}

	r, err := s.repository.GetEventForOrganizer(ctx, eventPGID, orgPGID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return MyEventDetailResponse{}, ErrEventNotFound
		}
		return MyEventDetailResponse{}, fmt.Errorf("event: get organizer event: %w", err)
	}

	tcRows, err := s.repository.ListTicketCategoriesWithInventoryForEvent(ctx, eventPGID)
	if err != nil {
		return MyEventDetailResponse{}, fmt.Errorf("event: list organizer event ticket categories: %w", err)
	}

	categories := make([]TicketCategoryAvailabilityResponse, 0, len(tcRows))
	for _, tc := range tcRows {
		categories = append(categories, TicketCategoryAvailabilityResponse{
			ID:                uuid.UUID(tc.ID.Bytes).String(),
			EventID:           uuid.UUID(tc.EventID.Bytes).String(),
			Name:              tc.Name,
			PriceMinor:        tc.PriceMinor,
			Currency:          tc.Currency,
			Capacity:          tc.Capacity,
			ReservedQuantity:  tc.ReservedQuantity,
			SoldQuantity:      tc.SoldQuantity,
			AvailableQuantity: tc.AvailableQuantity,
			IsActive:          tc.IsActive,
			CreatedAt:         tc.CreatedAt.Time,
			UpdatedAt:         tc.UpdatedAt.Time,
		})
	}

	return MyEventDetailResponse{
		Event: MyEventSummary{
			ID:                 uuid.UUID(r.ID.Bytes).String(),
			OrganizerProfileID: uuid.UUID(r.OrganizerProfileID.Bytes).String(),
			VenueBookingID:     uuid.UUID(r.VenueBookingID.Bytes).String(),
			VenueID:            uuid.UUID(r.VenueID.Bytes).String(),
			VenueName:          r.VenueName,
			VenueCity:          r.VenueCity,
			Title:              r.Title,
			Description:        r.Description,
			Status:             r.Status,
			BookingStatus:      r.BookingStatus,
			StartsAt:           r.StartsAt.Time,
			EndsAt:             r.EndsAt.Time,
			CreatedAt:          r.CreatedAt.Time,
			UpdatedAt:          r.UpdatedAt.Time,
		},
		TicketCategories: categories,
	}, nil
}
