package event

import (
	"context"
	"errors"
	"fmt"

	"github.com/Punith1117/ticket-forge/internal/database/sqlc"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Repository struct {
	pool *pgxpool.Pool
}

func NewRepository(pool *pgxpool.Pool) (*Repository, error) {
	if pool == nil {
		return nil, errors.New("event: database pool cannot be nil")
	}

	return &Repository{
		pool: pool,
	}, nil
}

func (r *Repository) LockVenueBookingForOrganizer(
	ctx context.Context,
	tx pgx.Tx,
	venueBookingID pgtype.UUID,
	organizerProfileID pgtype.UUID,
) (sqlc.LockVenueBookingForOrganizerRow, error) {
	booking, err := sqlc.New(tx).LockVenueBookingForOrganizer(
		ctx,
		sqlc.LockVenueBookingForOrganizerParams{
			ID:                 venueBookingID,
			OrganizerProfileID: organizerProfileID,
		},
	)
	if err != nil {
		return sqlc.LockVenueBookingForOrganizerRow{}, fmt.Errorf(
			"event: lock venue booking: %w",
			err,
		)
	}

	return booking, nil
}

func (r *Repository) GetVenueCapacityForBooking(
	ctx context.Context,
	tx pgx.Tx,
	venueBookingID pgtype.UUID,
) (int32, error) {
	capacity, err := sqlc.New(tx).GetVenueCapacityForBooking(
		ctx,
		venueBookingID,
	)
	if err != nil {
		return 0, fmt.Errorf(
			"event: get venue capacity: %w",
			err,
		)
	}

	return capacity, nil
}

func (r *Repository) HasActiveEventForVenueBooking(
	ctx context.Context,
	tx pgx.Tx,
	venueBookingID pgtype.UUID,
) (bool, error) {
	exists, err := sqlc.New(tx).HasActiveEventForVenueBooking(
		ctx,
		venueBookingID,
	)
	if err != nil {
		return false, fmt.Errorf(
			"event: check active event: %w",
			err,
		)
	}

	return exists, nil
}

func (r *Repository) CreateEvent(
	ctx context.Context,
	tx pgx.Tx,
	params sqlc.CreateEventParams,
) (sqlc.Event, error) {
	createdEvent, err := sqlc.New(tx).CreateEvent(ctx, params)
	if err != nil {
		return sqlc.Event{}, fmt.Errorf(
			"event: create event: %w",
			err,
		)
	}

	return createdEvent, nil
}

func (r *Repository) CreateTicketCategory(
	ctx context.Context,
	tx pgx.Tx,
	params sqlc.CreateTicketCategoryParams,
) (sqlc.TicketCategory, error) {
	category, err := sqlc.New(tx).CreateTicketCategory(ctx, params)
	if err != nil {
		return sqlc.TicketCategory{}, fmt.Errorf(
			"event: create ticket category: %w",
			err,
		)
	}

	return category, nil
}

// LockedOrganizerEvent represents an event locked for organizer mutations
// together with its associated venue booking end timestamp.
type LockedOrganizerEvent struct {
	sqlc.Event
	VenueBookingEndsAt pgtype.Timestamptz
}

// LockActiveEventForOrganizer locks an event belonging to the specified
// organizer within a transaction and loads its venue booking end timestamp.
func (r *Repository) LockActiveEventForOrganizer(
	ctx context.Context,
	tx pgx.Tx,
	eventID pgtype.UUID,
	organizerProfileID pgtype.UUID,
) (LockedOrganizerEvent, error) {
	var event LockedOrganizerEvent

	err := tx.QueryRow(ctx, `
		SELECT
			e.id,
			e.organizer_profile_id,
			e.title,
			e.description,
			e.status,
			e.booking_status,
			e.created_at,
			e.updated_at,
			e.venue_booking_id,
			vb.ends_at
		FROM events e
		JOIN venue_bookings vb
			ON vb.id = e.venue_booking_id
		WHERE e.id = $1
		  AND e.organizer_profile_id = $2
		FOR UPDATE OF e
	`,
		eventID,
		organizerProfileID,
	).Scan(
		&event.ID,
		&event.OrganizerProfileID,
		&event.Title,
		&event.Description,
		&event.Status,
		&event.BookingStatus,
		&event.CreatedAt,
		&event.UpdatedAt,
		&event.VenueBookingID,
		&event.VenueBookingEndsAt,
	)
	if err != nil {
		return LockedOrganizerEvent{}, fmt.Errorf(
			"event: lock event for organizer: %w",
			err,
		)
	}

	return event, nil
}

// UpdateActiveEventBookingStatus updates the booking status
// of an active event within a transaction.
func (r *Repository) UpdateActiveEventBookingStatus(
	ctx context.Context,
	tx pgx.Tx,
	eventID pgtype.UUID,
	bookingStatus string,
) (sqlc.Event, error) {
	updatedEvent, err := sqlc.New(tx).UpdateActiveEventBookingStatus(
		ctx,
		sqlc.UpdateActiveEventBookingStatusParams{
			ID:            eventID,
			BookingStatus: bookingStatus,
		},
	)
	if err != nil {
		return sqlc.Event{}, fmt.Errorf(
			"event: update booking status: %w",
			err,
		)
	}

	return updatedEvent, nil
}

func (r *Repository) CreateInventory(
	ctx context.Context,
	tx pgx.Tx,
	ticketCategoryID pgtype.UUID,
) error {
	err := sqlc.New(tx).CreateInventory(ctx, ticketCategoryID)
	if err != nil {
		return fmt.Errorf("event: create inventory: %w", err)
	}

	return nil
}

// CancelEvent updates an active event's status to 'cancelled' and booking_status to 'paused'.
func (r *Repository) CancelEvent(
	ctx context.Context,
	tx pgx.Tx,
	params sqlc.CancelEventParams,
) (sqlc.Event, error) {
	cancelledEvent, err := sqlc.New(tx).CancelEvent(ctx, params)
	if err != nil {
		return sqlc.Event{}, fmt.Errorf("event: cancel event: %w", err)
	}

	return cancelledEvent, nil
}

// InsertOutboxEvent inserts a transactional outbox event.
func (r *Repository) InsertOutboxEvent(
	ctx context.Context,
	tx pgx.Tx,
	params sqlc.InsertOutboxEventParams,
) (sqlc.OutboxEvent, error) {
	outboxEvent, err := sqlc.New(tx).InsertOutboxEvent(ctx, params)
	if err != nil {
		return sqlc.OutboxEvent{}, fmt.Errorf("event: insert outbox event: %w", err)
	}

	return outboxEvent, nil
}

// GetEventCancellationSummary retrieves cancellation and refund progress metrics.
func (r *Repository) GetEventCancellationSummary(
	ctx context.Context,
	eventID pgtype.UUID,
	organizerProfileID pgtype.UUID,
) (sqlc.GetEventCancellationSummaryRow, error) {
	summary, err := sqlc.New(r.pool).GetEventCancellationSummary(ctx, sqlc.GetEventCancellationSummaryParams{
		ID:                 eventID,
		OrganizerProfileID: organizerProfileID,
	})
	if err != nil {
		return sqlc.GetEventCancellationSummaryRow{}, fmt.Errorf("event: get cancellation summary: %w", err)
	}

	return summary, nil
}

func (r *Repository) ListPublicEvents(
	ctx context.Context,
	params sqlc.ListPublicEventsParams,
) ([]sqlc.ListPublicEventsRow, error) {
	return sqlc.New(r.pool).ListPublicEvents(ctx, params)
}

func (r *Repository) GetPublicEventByID(
	ctx context.Context,
	eventID pgtype.UUID,
) (sqlc.GetPublicEventByIDRow, error) {
	return sqlc.New(r.pool).GetPublicEventByID(ctx, eventID)
}

func (r *Repository) ListEventTicketCategoriesWithAvailability(
	ctx context.Context,
	eventID pgtype.UUID,
) ([]sqlc.ListEventTicketCategoriesWithAvailabilityRow, error) {
	return sqlc.New(r.pool).ListEventTicketCategoriesWithAvailability(ctx, eventID)
}

func (r *Repository) GetEventAvailabilitySummary(
	ctx context.Context,
	eventID pgtype.UUID,
) (sqlc.GetEventAvailabilitySummaryRow, error) {
	return sqlc.New(r.pool).GetEventAvailabilitySummary(ctx, eventID)
}

func (r *Repository) ListEventsByOrganizerProfile(
	ctx context.Context,
	organizerProfileID pgtype.UUID,
) ([]sqlc.ListEventsByOrganizerProfileRow, error) {
	return sqlc.New(r.pool).ListEventsByOrganizerProfile(ctx, organizerProfileID)
}

func (r *Repository) GetEventForOrganizer(
	ctx context.Context,
	eventID pgtype.UUID,
	organizerProfileID pgtype.UUID,
) (sqlc.GetEventForOrganizerRow, error) {
	return sqlc.New(r.pool).GetEventForOrganizer(ctx, sqlc.GetEventForOrganizerParams{
		ID:                 eventID,
		OrganizerProfileID: organizerProfileID,
	})
}

func (r *Repository) ListTicketCategoriesWithInventoryForEvent(
	ctx context.Context,
	eventID pgtype.UUID,
) ([]sqlc.ListTicketCategoriesWithInventoryForEventRow, error) {
	return sqlc.New(r.pool).ListTicketCategoriesWithInventoryForEvent(ctx, eventID)
}
