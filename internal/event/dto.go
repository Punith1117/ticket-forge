package event

import "time"

type CreateEventRequest struct {
	VenueBookingID   string                        `json:"venue_booking_id"`
	Title            string                        `json:"title"`
	Description      string                        `json:"description"`
	TicketCategories []CreateTicketCategoryRequest `json:"ticket_categories"`
}

type CreateTicketCategoryRequest struct {
	Name       string `json:"name"`
	PriceMinor int64  `json:"price_minor"`
	Capacity   int32  `json:"capacity"`
}

type EventResponse struct {
	ID                 string    `json:"id"`
	OrganizerProfileID string    `json:"organizer_profile_id"`
	VenueBookingID     string    `json:"venue_booking_id"`
	Title              string    `json:"title"`
	Description        string    `json:"description"`
	Status             string    `json:"status"`
	BookingStatus      string    `json:"booking_status"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

type TicketCategoryResponse struct {
	ID         string    `json:"id"`
	EventID    string    `json:"event_id"`
	Name       string    `json:"name"`
	PriceMinor int64     `json:"price_minor"`
	Currency   string    `json:"currency"`
	Capacity   int32     `json:"capacity"`
	IsActive   bool      `json:"is_active"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type CreateEventResponse struct {
	Message          string                   `json:"message"`
	Event            EventResponse            `json:"event"`
	TicketCategories []TicketCategoryResponse `json:"ticket_categories"`
}

type UpdateBookingStatusRequest struct {
	BookingStatus string `json:"booking_status"`
}

type UpdateBookingStatusResponse struct {
	Message string        `json:"message"`
	Event   EventResponse `json:"event"`
}

type CancelEventRequest struct {
	Reason string `json:"reason,omitempty"`
}

type CancelEventResponse struct {
	Message string        `json:"message"`
	Event   EventResponse `json:"event"`
}

type EventCancellationSummaryResponse struct {
	EventID                  string `json:"event_id"`
	Status                   string `json:"status"`
	BookingStatus            string `json:"booking_status"`
	TotalBookings            int64  `json:"total_bookings"`
	CancelledBookings        int64  `json:"cancelled_bookings"`
	CancelledReservations    int64  `json:"cancelled_reservations"`
	RefundsPending           int64  `json:"refunds_pending"`
	RefundsProcessing        int64  `json:"refunds_processing"`
	RefundsSucceeded         int64  `json:"refunds_succeeded"`
	RefundsFailed            int64  `json:"refunds_failed"`
	TotalRefundedAmountMinor int64  `json:"total_refunded_amount_minor"`
}

type PublicEventVenueSummary struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Slug          string `json:"slug"`
	StreetAddress string `json:"street_address,omitempty"`
	City          string `json:"city"`
	State         string `json:"state"`
	PostalCode    string `json:"postal_code,omitempty"`
	Timezone      string `json:"timezone"`
}

type PublicEventOrganizerSummary struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
}

type PublicEventResponse struct {
	ID            string                      `json:"id"`
	Title         string                      `json:"title"`
	Description   string                      `json:"description"`
	Status        string                      `json:"status"`
	BookingStatus string                      `json:"booking_status"`
	StartsAt      time.Time                   `json:"starts_at"`
	EndsAt        time.Time                   `json:"ends_at"`
	Venue         PublicEventVenueSummary     `json:"venue"`
	Organizer     PublicEventOrganizerSummary `json:"organizer"`
	CreatedAt     time.Time                   `json:"created_at"`
	UpdatedAt     time.Time                   `json:"updated_at"`
}

type ListPublicEventsResponse struct {
	Events []PublicEventResponse `json:"events"`
}

type GetPublicEventResponse struct {
	Event PublicEventResponse `json:"event"`
}

type TicketCategoryAvailabilityResponse struct {
	ID                string    `json:"id"`
	EventID           string    `json:"event_id"`
	Name              string    `json:"name"`
	PriceMinor        int64     `json:"price_minor"`
	Currency          string    `json:"currency"`
	Capacity          int32     `json:"capacity"`
	ReservedQuantity  int32     `json:"reserved_quantity"`
	SoldQuantity      int32     `json:"sold_quantity"`
	AvailableQuantity int32     `json:"available_quantity"`
	IsActive          bool      `json:"is_active"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type ListTicketCategoriesResponse struct {
	EventID          string                               `json:"event_id"`
	TicketCategories []TicketCategoryAvailabilityResponse `json:"ticket_categories"`
}

type EventAvailabilityResponse struct {
	EventID               string `json:"event_id"`
	Status                string `json:"status"`
	BookingStatus         string `json:"booking_status"`
	EffectiveAvailability string `json:"effective_availability"`
	IsBookable            bool   `json:"is_bookable"`
	TotalCapacity         int64  `json:"total_capacity"`
	TotalReserved         int64  `json:"total_reserved"`
	TotalSold             int64  `json:"total_sold"`
	TotalAvailable        int64  `json:"total_available"`
}

type MyEventSummary struct {
	ID                 string    `json:"id"`
	OrganizerProfileID string    `json:"organizer_profile_id"`
	VenueBookingID     string    `json:"venue_booking_id"`
	VenueID            string    `json:"venue_id"`
	VenueName          string    `json:"venue_name"`
	VenueCity          string    `json:"venue_city"`
	Title              string    `json:"title"`
	Description        string    `json:"description"`
	Status             string    `json:"status"`
	BookingStatus      string    `json:"booking_status"`
	StartsAt           time.Time `json:"starts_at"`
	EndsAt             time.Time `json:"ends_at"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

type ListMyEventsResponse struct {
	Events []MyEventSummary `json:"events"`
}

type MyEventDetailResponse struct {
	Event            MyEventSummary                       `json:"event"`
	TicketCategories []TicketCategoryAvailabilityResponse `json:"ticket_categories"`
}

type PublicEventsFilter struct {
	Query         string
	City          string
	VenueID       string
	OrganizerID   string
	StartsAfter   *time.Time
	StartsBefore  *time.Time
	BookingStatus string
	Sort          string
}
