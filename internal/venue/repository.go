package venue

import (
	"context"
	"errors"
	"time"

	"github.com/Punith1117/ticket-forge/internal/database/sqlc"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Repository struct {
	pool    *pgxpool.Pool
	queries *sqlc.Queries
}

func NewRepository(pool *pgxpool.Pool) (*Repository, error) {
	if pool == nil {
		return nil, errors.New("venue: database pool cannot be nil")
	}

	return &Repository{
		pool:    pool,
		queries: sqlc.New(pool),
	}, nil
}

func (r *Repository) ListPublicVenues(ctx context.Context, city, query *string) ([]sqlc.Venue, error) {
	var cityParam, queryParam pgtype.Text
	if city != nil && *city != "" {
		cityParam = pgtype.Text{String: *city, Valid: true}
	}
	if query != nil && *query != "" {
		queryParam = pgtype.Text{String: *query, Valid: true}
	}

	return r.queries.ListPublicVenues(ctx, sqlc.ListPublicVenuesParams{
		City:  cityParam,
		Query: queryParam,
	})
}

func (r *Repository) GetPublicVenueByID(ctx context.Context, venueID pgtype.UUID) (sqlc.Venue, error) {
	v, err := r.queries.GetPublicVenueByID(ctx, venueID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return sqlc.Venue{}, ErrVenueNotFound
		}
		return sqlc.Venue{}, err
	}
	return v, nil
}

func (r *Repository) ListActiveVenueBookingsInWindow(
	ctx context.Context,
	venueID pgtype.UUID,
	windowStart, windowEnd time.Time,
) ([]sqlc.ListActiveVenueBookingsInWindowRow, error) {
	return r.queries.ListActiveVenueBookingsInWindow(ctx, sqlc.ListActiveVenueBookingsInWindowParams{
		VenueID:     venueID,
		WindowStart: pgtype.Timestamptz{Time: windowStart, Valid: true},
		WindowEnd:   pgtype.Timestamptz{Time: windowEnd, Valid: true},
	})
}

func (r *Repository) ListPublicVenueEvents(ctx context.Context, venueID pgtype.UUID) ([]sqlc.ListPublicVenueEventsRow, error) {
	return r.queries.ListPublicVenueEvents(ctx, venueID)
}
