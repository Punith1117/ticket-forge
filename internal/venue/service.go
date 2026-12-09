package venue

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Punith1117/ticket-forge/internal/database/sqlc"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	defaultAvailabilityWindow = 7 * 24 * time.Hour
	maxAvailabilityWindow     = 31 * 24 * time.Hour
	minBookableSlotDuration   = 15 * time.Minute
)

type Service struct {
	repository *Repository
	now        func() time.Time
}

func NewService(pool *pgxpool.Pool) (*Service, error) {
	repo, err := NewRepository(pool)
	if err != nil {
		return nil, err
	}

	return &Service{
		repository: repo,
		now:        time.Now,
	}, nil
}

func (s *Service) ListVenues(ctx context.Context, city, query string) (ListVenuesResponse, error) {
	c := strings.TrimSpace(city)
	q := strings.TrimSpace(query)

	var cityPtr, queryPtr *string
	if c != "" {
		cityPtr = &c
	}
	if q != "" {
		queryPtr = &q
	}

	venues, err := s.repository.ListPublicVenues(ctx, cityPtr, queryPtr)
	if err != nil {
		return ListVenuesResponse{}, fmt.Errorf("venue: list venues: %w", err)
	}

	items := make([]VenueResponse, 0, len(venues))
	for _, v := range venues {
		items = append(items, toVenueResponse(v))
	}

	return ListVenuesResponse{Venues: items}, nil
}

func (s *Service) GetVenue(ctx context.Context, venueID string) (GetVenueResponse, error) {
	parsedID, err := uuid.Parse(strings.TrimSpace(venueID))
	if err != nil {
		return GetVenueResponse{}, ErrInvalidVenueID
	}

	v, err := s.repository.GetPublicVenueByID(ctx, pgtype.UUID{Bytes: parsedID, Valid: true})
	if err != nil {
		if errors.Is(err, ErrVenueNotFound) {
			return GetVenueResponse{}, ErrVenueNotFound
		}
		return GetVenueResponse{}, fmt.Errorf("venue: get venue: %w", err)
	}

	return GetVenueResponse{Venue: toVenueResponse(v)}, nil
}

func (s *Service) GetVenueAvailability(
	ctx context.Context,
	venueID string,
	from, to *time.Time,
) (VenueAvailabilityResponse, error) {
	parsedID, err := uuid.Parse(strings.TrimSpace(venueID))
	if err != nil {
		return VenueAvailabilityResponse{}, ErrInvalidVenueID
	}

	windowStart, windowEnd, err := s.resolveAvailabilityWindow(from, to)
	if err != nil {
		return VenueAvailabilityResponse{}, err
	}

	venuePGID := pgtype.UUID{Bytes: parsedID, Valid: true}
	v, err := s.repository.GetPublicVenueByID(ctx, venuePGID)
	if err != nil {
		if errors.Is(err, ErrVenueNotFound) {
			return VenueAvailabilityResponse{}, ErrVenueNotFound
		}
		return VenueAvailabilityResponse{}, fmt.Errorf("venue: get venue for availability: %w", err)
	}

	rows, err := s.repository.ListActiveVenueBookingsInWindow(ctx, venuePGID, windowStart, windowEnd)
	if err != nil {
		return VenueAvailabilityResponse{}, fmt.Errorf("venue: list venue bookings: %w", err)
	}

	booked := make([]TimeSlot, 0, len(rows))
	for _, row := range rows {
		booked = append(booked, TimeSlot{
			StartsAt: row.StartsAt.Time.UTC(),
			EndsAt:   row.EndsAt.Time.UTC(),
		})
	}

	available := computeAvailableSlots(windowStart.UTC(), windowEnd.UTC(), booked)

	return VenueAvailabilityResponse{
		VenueID:        uuidString(v.ID),
		Timezone:       v.Timezone,
		WindowStart:    windowStart.UTC(),
		WindowEnd:      windowEnd.UTC(),
		BookedSlots:    booked,
		AvailableSlots: available,
	}, nil
}

func (s *Service) ListVenueEvents(ctx context.Context, venueID string) (ListVenueEventsResponse, error) {
	parsedID, err := uuid.Parse(strings.TrimSpace(venueID))
	if err != nil {
		return ListVenueEventsResponse{}, ErrInvalidVenueID
	}

	venuePGID := pgtype.UUID{Bytes: parsedID, Valid: true}
	if _, err := s.repository.GetPublicVenueByID(ctx, venuePGID); err != nil {
		if errors.Is(err, ErrVenueNotFound) {
			return ListVenueEventsResponse{}, ErrVenueNotFound
		}
		return ListVenueEventsResponse{}, fmt.Errorf("venue: verify venue for events: %w", err)
	}

	rows, err := s.repository.ListPublicVenueEvents(ctx, venuePGID)
	if err != nil {
		return ListVenueEventsResponse{}, fmt.Errorf("venue: list venue events: %w", err)
	}

	items := make([]VenueEventItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, VenueEventItem{
			ID:                   uuidString(row.ID),
			OrganizerProfileID:   uuidString(row.OrganizerProfileID),
			OrganizerDisplayName: row.OrganizerDisplayName,
			VenueBookingID:       uuidString(row.VenueBookingID),
			Title:                row.Title,
			Description:          row.Description,
			Status:               row.Status,
			BookingStatus:        row.BookingStatus,
			StartsAt:             row.StartsAt.Time,
			EndsAt:               row.EndsAt.Time,
			CreatedAt:            row.CreatedAt.Time,
			UpdatedAt:            row.UpdatedAt.Time,
		})
	}

	return ListVenueEventsResponse{
		VenueID: parsedID.String(),
		Events:  items,
	}, nil
}

func (s *Service) resolveAvailabilityWindow(from, to *time.Time) (time.Time, time.Time, error) {
	now := s.now().UTC()

	var start time.Time
	if from != nil {
		start = from.UTC()
	} else {
		start = now
	}

	var end time.Time
	if to != nil {
		end = to.UTC()
	} else {
		end = start.Add(defaultAvailabilityWindow)
	}

	if !end.After(start) {
		return time.Time{}, time.Time{}, ErrInvalidAvailabilityWindow
	}

	if end.Sub(start) > maxAvailabilityWindow {
		return time.Time{}, time.Time{}, ErrInvalidAvailabilityWindow
	}

	return start, end, nil
}

// computeAvailableSlots returns contiguous free intervals within [windowStart, windowEnd)
// that are at least minBookableSlotDuration long, given booked slots ordered by StartsAt ASC.
func computeAvailableSlots(windowStart, windowEnd time.Time, booked []TimeSlot) []TimeSlot {
	available := make([]TimeSlot, 0)
	cursor := windowStart

	for _, b := range booked {
		if b.EndsAt.Before(cursor) || b.EndsAt.Equal(cursor) {
			continue
		}
		if b.StartsAt.After(windowEnd) || b.StartsAt.Equal(windowEnd) {
			break
		}
		if b.StartsAt.After(cursor) {
			if b.StartsAt.Sub(cursor) >= minBookableSlotDuration {
				available = append(available, TimeSlot{
					StartsAt: cursor,
					EndsAt:   b.StartsAt,
				})
			}
		}
		if b.EndsAt.After(cursor) {
			cursor = b.EndsAt
		}
	}

	if windowEnd.After(cursor) && windowEnd.Sub(cursor) >= minBookableSlotDuration {
		available = append(available, TimeSlot{
			StartsAt: cursor,
			EndsAt:   windowEnd,
		})
	}

	return available
}

func toVenueResponse(v sqlc.Venue) VenueResponse {
	return VenueResponse{
		ID:            uuidString(v.ID),
		Name:          v.Name,
		Slug:          v.Slug,
		StreetAddress: v.StreetAddress,
		City:          v.City,
		State:         v.State,
		PostalCode:    v.PostalCode,
		CountryCode:   v.CountryCode,
		Timezone:      v.Timezone,
		Capacity:      v.Capacity,
		IsActive:      v.IsActive,
		CreatedAt:     v.CreatedAt.Time,
		UpdatedAt:     v.UpdatedAt.Time,
	}
}

func uuidString(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	return uuid.UUID(u.Bytes).String()
}
