package testfixtures

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

// TicketCategorySpec configures a ticket category and its initial inventory
// when building an event.
type TicketCategorySpec struct {
	ID               string
	Name             string
	PriceMinor       int64
	Currency         string
	Capacity         int32
	IsActive         bool
	ReservedQuantity int32
	SoldQuantity     int32
}

// TicketCategory represents a persisted ticket_categories row with its
// inventory counts.
type TicketCategory struct {
	ID               string
	EventID          string
	Name             string
	PriceMinor       int64
	Currency         string
	Capacity         int32
	IsActive         bool
	ReservedQuantity int32
	SoldQuantity     int32
}

// Event represents a persisted event record and its ticket categories.
type Event struct {
	ID                 string
	OrganizerProfileID string
	VenueBookingID     string
	Title              string
	Description        string
	Status             string
	BookingStatus      string
	Categories         []TicketCategory
}

// DefaultCategory returns the first ticket category of the event, failing the
// test if the event has none.
func (e Event) DefaultCategory(t *testing.T) TicketCategory {
	t.Helper()
	if len(e.Categories) == 0 {
		t.Fatal("testfixtures: event has no ticket categories")
	}
	return e.Categories[0]
}

// EventBuilder builds and persists event, ticket_categories, and inventory
// records for tests.
type EventBuilder struct {
	db                DBTX
	id                string
	organizerID       string
	venueBookingID    string
	title             string
	description       string
	status            string
	bookingStatus     string
	categories        []TicketCategorySpec
	withoutCategories bool
}

// NewEvent returns an EventBuilder with sensible defaults.
func NewEvent(db DBTX) *EventBuilder {
	return &EventBuilder{
		db:            db,
		title:         "Test Event",
		description:   "Test event description",
		status:        "active",
		bookingStatus: "open",
	}
}

// WithID sets an explicit UUID for the event.
func (b *EventBuilder) WithID(id string) *EventBuilder {
	b.id = id
	return b
}

// WithOrganizerID associates the event with an existing organizer profile.
func (b *EventBuilder) WithOrganizerID(organizerID string) *EventBuilder {
	b.organizerID = organizerID
	return b
}

// WithVenueBookingID associates the event with an existing venue booking.
func (b *EventBuilder) WithVenueBookingID(venueBookingID string) *EventBuilder {
	b.venueBookingID = venueBookingID
	return b
}

// WithTitle sets the event title.
func (b *EventBuilder) WithTitle(title string) *EventBuilder {
	b.title = title
	return b
}

// WithDescription sets the event description.
func (b *EventBuilder) WithDescription(description string) *EventBuilder {
	b.description = description
	return b
}

// WithStatus sets the event status (default "active").
func (b *EventBuilder) WithStatus(status string) *EventBuilder {
	b.status = status
	return b
}

// WithBookingStatus sets the event booking status (default "open").
func (b *EventBuilder) WithBookingStatus(bookingStatus string) *EventBuilder {
	b.bookingStatus = bookingStatus
	return b
}

// WithTicketCategory appends an active INR ticket category with zero initial
// reserved/sold inventory.
func (b *EventBuilder) WithTicketCategory(name string, priceMinor int64, capacity int32) *EventBuilder {
	b.categories = append(b.categories, TicketCategorySpec{
		Name:       name,
		PriceMinor: priceMinor,
		Currency:   "INR",
		Capacity:   capacity,
		IsActive:   true,
	})
	return b
}

// WithCategory appends a fully customized ticket category specification.
func (b *EventBuilder) WithCategory(spec TicketCategorySpec) *EventBuilder {
	if spec.Currency == "" {
		spec.Currency = "INR"
	}
	if spec.Name == "" {
		spec.Name = "General"
	}
	if spec.Capacity <= 0 {
		spec.Capacity = 100
	}
	b.categories = append(b.categories, spec)
	return b
}

// WithoutCategories prevents creating a default ticket category when none are
// explicitly configured.
func (b *EventBuilder) WithoutCategories() *EventBuilder {
	b.withoutCategories = true
	return b
}

// Create inserts the event, its ticket categories, and their inventory rows,
// provisioning a default organizer and venue booking if omitted.
func (b *EventBuilder) Create(t *testing.T, ctx context.Context) Event {
	t.Helper()

	organizerID := b.organizerID
	venueBookingID := b.venueBookingID

	if organizerID == "" && venueBookingID != "" {
		err := b.db.QueryRow(ctx, `
			SELECT organizer_profile_id::text
			FROM venue_bookings
			WHERE id = $1
		`, venueBookingID).Scan(&organizerID)
		if err != nil {
			t.Fatalf("testfixtures: failed to look up organizer for venue booking %s: %v", venueBookingID, err)
		}
	}

	if organizerID == "" {
		organizerID = NewOrganizer(b.db).Create(t, ctx).ID
	}

	if venueBookingID == "" {
		venueBookingID = NewVenueBooking(b.db).WithOrganizerID(organizerID).Create(t, ctx).ID
	}

	id := b.id
	if id == "" {
		id = uuid.NewString()
	}

	var out Event
	err := b.db.QueryRow(ctx, `
		INSERT INTO events (
			id,
			organizer_profile_id,
			venue_booking_id,
			title,
			description,
			status,
			booking_status
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id::text, organizer_profile_id::text, venue_booking_id::text, title, description, status, booking_status
	`, id, organizerID, venueBookingID, b.title, b.description, b.status, b.bookingStatus).Scan(
		&out.ID,
		&out.OrganizerProfileID,
		&out.VenueBookingID,
		&out.Title,
		&out.Description,
		&out.Status,
		&out.BookingStatus,
	)
	if err != nil {
		t.Fatalf("testfixtures: failed to create event: %v", err)
	}

	specs := b.categories
	if len(specs) == 0 && !b.withoutCategories {
		specs = []TicketCategorySpec{
			{
				Name:       "General",
				PriceMinor: 50000,
				Currency:   "INR",
				Capacity:   100,
				IsActive:   true,
			},
		}
	}

	for _, spec := range specs {
		catID := spec.ID
		if catID == "" {
			catID = uuid.NewString()
		}
		currency := spec.Currency
		if currency == "" {
			currency = "INR"
		}

		var cat TicketCategory
		err := b.db.QueryRow(ctx, `
			INSERT INTO ticket_categories (id, event_id, name, price_minor, currency, capacity, is_active)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			RETURNING id::text, event_id::text, name, price_minor, currency, capacity, is_active
		`, catID, out.ID, spec.Name, spec.PriceMinor, currency, spec.Capacity, spec.IsActive).Scan(
			&cat.ID,
			&cat.EventID,
			&cat.Name,
			&cat.PriceMinor,
			&cat.Currency,
			&cat.Capacity,
			&cat.IsActive,
		)
		if err != nil {
			t.Fatalf("testfixtures: failed to create ticket category %q: %v", spec.Name, err)
		}

		_, err = b.db.Exec(ctx, `
			INSERT INTO inventory (ticket_category_id, reserved_quantity, sold_quantity)
			VALUES ($1, $2, $3)
		`, cat.ID, spec.ReservedQuantity, spec.SoldQuantity)
		if err != nil {
			t.Fatalf("testfixtures: failed to create inventory for ticket category %s: %v", cat.ID, err)
		}

		cat.ReservedQuantity = spec.ReservedQuantity
		cat.SoldQuantity = spec.SoldQuantity
		out.Categories = append(out.Categories, cat)
	}

	return out
}
