package testfixtures

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Punith1117/ticket-forge/internal/security"
	"github.com/google/uuid"
)

// User represents a persisted user record created by UserBuilder.
type User struct {
	ID              string
	Email           string
	PasswordHash    string
	DisplayName     string
	EmailVerifiedAt time.Time
}

// UserBuilder builds and persists user records for tests.
type UserBuilder struct {
	db              DBTX
	id              string
	email           string
	passwordHash    string
	displayName     string
	emailVerifiedAt time.Time
}

// NewUser returns a UserBuilder with sensible defaults.
func NewUser(db DBTX) *UserBuilder {
	return &UserBuilder{
		db:              db,
		email:           fmt.Sprintf("user_%s@example.com", uniqueSuffix()),
		passwordHash:    "hash_placeholder",
		displayName:     "Test User",
		emailVerifiedAt: nowUTC(),
	}
}

// WithID sets an explicit UUID for the user.
func (b *UserBuilder) WithID(id string) *UserBuilder {
	b.id = id
	return b
}

// WithEmail sets the user's email address.
func (b *UserBuilder) WithEmail(email string) *UserBuilder {
	b.email = email
	return b
}

// WithPasswordHash sets the user's password hash.
func (b *UserBuilder) WithPasswordHash(hash string) *UserBuilder {
	b.passwordHash = hash
	return b
}

// WithDisplayName sets the user's display name.
func (b *UserBuilder) WithDisplayName(name string) *UserBuilder {
	b.displayName = name
	return b
}

// WithEmailVerified marks the user's email as verified at the current UTC time.
func (b *UserBuilder) WithEmailVerified() *UserBuilder {
	b.emailVerifiedAt = nowUTC()
	return b
}

// WithEmailVerifiedAt sets the exact email verification timestamp.
func (b *UserBuilder) WithEmailVerifiedAt(t time.Time) *UserBuilder {
	b.emailVerifiedAt = t.UTC()
	return b
}

// Create inserts the user into the database and returns the persisted User.
func (b *UserBuilder) Create(t *testing.T, ctx context.Context) User {
	t.Helper()

	id := b.id
	if id == "" {
		id = uuid.NewString()
	}

	var out User
	err := b.db.QueryRow(ctx, `
		INSERT INTO users (id, email, password_hash, display_name, email_verified_at)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id::text, email, password_hash, display_name, email_verified_at
	`, id, b.email, b.passwordHash, b.displayName, b.emailVerifiedAt).Scan(
		&out.ID,
		&out.Email,
		&out.PasswordHash,
		&out.DisplayName,
		&out.EmailVerifiedAt,
	)
	if err != nil {
		t.Fatalf("testfixtures: failed to create user: %v", err)
	}

	return out
}

// Session represents a persisted session record created by SessionBuilder.
type Session struct {
	ID                string
	UserID            string
	RawToken          string
	TokenHash         string
	IdleExpiresAt     time.Time
	AbsoluteExpiresAt time.Time
	RevokedAt         *time.Time
}

// SessionBuilder builds and persists session records for tests.
type SessionBuilder struct {
	db                DBTX
	id                string
	userID            string
	rawToken          string
	tokenHash         string
	idleExpiresAt     time.Time
	absoluteExpiresAt time.Time
	revokedAt         *time.Time
}

// NewSession returns a SessionBuilder with sensible defaults.
func NewSession(db DBTX) *SessionBuilder {
	now := nowUTC()
	return &SessionBuilder{
		db:                db,
		idleExpiresAt:     now.Add(30 * time.Minute),
		absoluteExpiresAt: now.Add(7 * 24 * time.Hour),
	}
}

// WithID sets an explicit UUID for the session.
func (b *SessionBuilder) WithID(id string) *SessionBuilder {
	b.id = id
	return b
}

// WithUserID associates the session with an existing user.
func (b *SessionBuilder) WithUserID(userID string) *SessionBuilder {
	b.userID = userID
	return b
}

// WithToken sets a raw token and derives its SHA-256 token hash.
func (b *SessionBuilder) WithToken(rawToken string) *SessionBuilder {
	b.rawToken = rawToken
	b.tokenHash = security.HashToken(rawToken)
	return b
}

// WithTokenHash sets the hashed session token directly.
func (b *SessionBuilder) WithTokenHash(tokenHash string) *SessionBuilder {
	b.tokenHash = tokenHash
	return b
}

// WithIdleExpiresAt sets the session idle expiration timestamp.
func (b *SessionBuilder) WithIdleExpiresAt(t time.Time) *SessionBuilder {
	b.idleExpiresAt = t.UTC()
	return b
}

// WithAbsoluteExpiresAt sets the session absolute expiration timestamp.
func (b *SessionBuilder) WithAbsoluteExpiresAt(t time.Time) *SessionBuilder {
	b.absoluteExpiresAt = t.UTC()
	return b
}

// WithRevokedAt marks the session as revoked at the given timestamp.
func (b *SessionBuilder) WithRevokedAt(t time.Time) *SessionBuilder {
	v := t.UTC()
	b.revokedAt = &v
	return b
}

// Create inserts the session into the database, creating a user if UserID was not set.
func (b *SessionBuilder) Create(t *testing.T, ctx context.Context) Session {
	t.Helper()

	userID := b.userID
	if userID == "" {
		userID = NewUser(b.db).Create(t, ctx).ID
	}

	rawToken := b.rawToken
	tokenHash := b.tokenHash
	if tokenHash == "" {
		var err error
		rawToken, err = security.GenerateToken()
		if err != nil {
			t.Fatalf("testfixtures: failed to generate session token: %v", err)
		}
		tokenHash = security.HashToken(rawToken)
	}

	id := b.id
	if id == "" {
		id = uuid.NewString()
	}

	var out Session
	out.RawToken = rawToken
	err := b.db.QueryRow(ctx, `
		INSERT INTO sessions (id, user_id, token_hash, idle_expires_at, absolute_expires_at, revoked_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id::text, user_id::text, token_hash, idle_expires_at, absolute_expires_at, revoked_at
	`, id, userID, tokenHash, b.idleExpiresAt, b.absoluteExpiresAt, b.revokedAt).Scan(
		&out.ID,
		&out.UserID,
		&out.TokenHash,
		&out.IdleExpiresAt,
		&out.AbsoluteExpiresAt,
		&out.RevokedAt,
	)
	if err != nil {
		t.Fatalf("testfixtures: failed to create session: %v", err)
	}

	return out
}
