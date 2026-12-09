package venue

import "time"

type VenueResponse struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Slug          string    `json:"slug"`
	StreetAddress string    `json:"street_address"`
	City          string    `json:"city"`
	State         string    `json:"state"`
	PostalCode    string    `json:"postal_code"`
	CountryCode   string    `json:"country_code"`
	Timezone      string    `json:"timezone"`
	Capacity      int32     `json:"capacity"`
	IsActive      bool      `json:"is_active"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type ListVenuesResponse struct {
	Venues []VenueResponse `json:"venues"`
}

type GetVenueResponse struct {
	Venue VenueResponse `json:"venue"`
}

type TimeSlot struct {
	StartsAt time.Time `json:"starts_at"`
	EndsAt   time.Time `json:"ends_at"`
}

type VenueAvailabilityResponse struct {
	VenueID        string     `json:"venue_id"`
	Timezone       string     `json:"timezone"`
	WindowStart    time.Time  `json:"window_start"`
	WindowEnd      time.Time  `json:"window_end"`
	BookedSlots    []TimeSlot `json:"booked_slots"`
	AvailableSlots []TimeSlot `json:"available_slots"`
}

type VenueEventItem struct {
	ID                   string    `json:"id"`
	OrganizerProfileID   string    `json:"organizer_profile_id"`
	OrganizerDisplayName string    `json:"organizer_display_name"`
	VenueBookingID       string    `json:"venue_booking_id"`
	Title                string    `json:"title"`
	Description          string    `json:"description"`
	Status               string    `json:"status"`
	BookingStatus        string    `json:"booking_status"`
	StartsAt             time.Time `json:"starts_at"`
	EndsAt               time.Time `json:"ends_at"`
	CreatedAt            time.Time `json:"created_at"`
	UpdatedAt            time.Time `json:"updated_at"`
}

type ListVenueEventsResponse struct {
	VenueID string           `json:"venue_id"`
	Events  []VenueEventItem `json:"events"`
}
