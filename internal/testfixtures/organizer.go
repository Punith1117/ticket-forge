package testfixtures

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

// Organizer represents a persisted organizer_profiles record.
type Organizer struct {
	ID          string
	UserID      string
	DisplayName string
	Status      string
}

// OrganizerBuilder builds and persists organizer profile records for tests.
type OrganizerBuilder struct {
	db          DBTX
	id          string
	userID      string
	displayName string
	status      string
}

// NewOrganizer returns an OrganizerBuilder with sensible defaults.
func NewOrganizer(db DBTX) *OrganizerBuilder {
	return &OrganizerBuilder{
		db:          db,
		displayName: "Test Organizer",
		status:      "active",
	}
}

// WithID sets an explicit UUID for the organizer profile.
func (b *OrganizerBuilder) WithID(id string) *OrganizerBuilder {
	b.id = id
	return b
}

// WithUserID associates the organizer profile with an existing user.
func (b *OrganizerBuilder) WithUserID(userID string) *OrganizerBuilder {
	b.userID = userID
	return b
}

// WithDisplayName sets the organizer's display name.
func (b *OrganizerBuilder) WithDisplayName(name string) *OrganizerBuilder {
	b.displayName = name
	return b
}

// WithStatus sets the organizer's status (default "active").
func (b *OrganizerBuilder) WithStatus(status string) *OrganizerBuilder {
	b.status = status
	return b
}

// Create inserts the organizer profile into the database, creating a user if
// UserID was not set.
func (b *OrganizerBuilder) Create(t *testing.T, ctx context.Context) Organizer {
	t.Helper()

	userID := b.userID
	if userID == "" {
		userID = NewUser(b.db).Create(t, ctx).ID
	}

	id := b.id
	if id == "" {
		id = uuid.NewString()
	}

	var out Organizer
	err := b.db.QueryRow(ctx, `
		INSERT INTO organizer_profiles (id, user_id, display_name, status)
		VALUES ($1, $2, $3, $4)
		RETURNING id::text, user_id::text, display_name, status
	`, id, userID, b.displayName, b.status).Scan(
		&out.ID,
		&out.UserID,
		&out.DisplayName,
		&out.Status,
	)
	if err != nil {
		t.Fatalf("testfixtures: failed to create organizer: %v", err)
	}

	return out
}
