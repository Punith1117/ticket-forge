package organizer

import "time"

type ProfileResponse struct {
	ID          string    `json:"id"`
	DisplayName string    `json:"display_name"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
}

type CreateProfileResponse struct {
	Message string          `json:"message"`
	Profile ProfileResponse `json:"profile"`
}

type GetMyProfileResponse struct {
	Profile ProfileResponse `json:"profile"`
}

type PublicOrganizerResponse struct {
	ID          string    `json:"id"`
	DisplayName string    `json:"display_name"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
}

type GetPublicOrganizerResponse struct {
	Organizer PublicOrganizerResponse `json:"organizer"`
}

type OrganizerVenueSummary struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Slug     string `json:"slug"`
	City     string `json:"city"`
	State    string `json:"state"`
	Timezone string `json:"timezone"`
}

type OrganizerEventItem struct {
	ID            string                `json:"id"`
	Title         string                `json:"title"`
	Description   string                `json:"description"`
	Status        string                `json:"status"`
	BookingStatus string                `json:"booking_status"`
	StartsAt      time.Time             `json:"starts_at"`
	EndsAt        time.Time             `json:"ends_at"`
	Venue         OrganizerVenueSummary `json:"venue"`
	CreatedAt     time.Time             `json:"created_at"`
	UpdatedAt     time.Time             `json:"updated_at"`
}

type ListOrganizerEventsResponse struct {
	OrganizerID string               `json:"organizer_id"`
	Events      []OrganizerEventItem `json:"events"`
}
