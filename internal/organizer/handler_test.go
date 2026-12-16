package organizer

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Punith1117/ticket-forge/internal/auth"
	"github.com/Punith1117/ticket-forge/internal/security"
	"github.com/Punith1117/ticket-forge/internal/testdb"
	"github.com/Punith1117/ticket-forge/internal/testfixtures"
	"github.com/jackc/pgx/v5/pgxpool"
)

func setupTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()

	return testdb.New(t)
}

func setupAuthenticatedRequest(t *testing.T, pool *pgxpool.Pool) (*http.ServeMux, *http.Request, string) {
	t.Helper()

	ctx := context.Background()

	userID := testfixtures.NewUser(pool).
		WithDisplayName("Test Organizer").
		Create(t, ctx).ID
	rawToken := testfixtures.NewSession(pool).
		WithUserID(userID).
		Create(t, ctx).RawToken

	// Construct the real authentication service and handler.
	keyRing, err := security.NewKeyRing(1, map[int][]byte{
		1: make([]byte, security.AES256KeySize),
	})
	if err != nil {
		t.Fatal(err)
	}

	encrypter, err := security.NewTokenEncrypter(keyRing)
	if err != nil {
		t.Fatal(err)
	}

	authService, err := auth.NewService(pool, encrypter)
	if err != nil {
		t.Fatal(err)
	}

	authHandler := auth.NewHandler(authService, slog.Default(), false)

	organizerService, err := NewService(pool)
	if err != nil {
		t.Fatal(err)
	}

	organizerHandler := NewHandler(organizerService, slog.Default())

	mux := http.NewServeMux()
	organizerHandler.RegisterRoutes(mux, authHandler)

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/organizer-profiles",
		nil,
	)
	req.AddCookie(&http.Cookie{
		Name:  auth.SessionCookieName,
		Value: rawToken,
	})

	return mux, req, userID
}

func TestCreateProfile(t *testing.T) {
	t.Parallel()

	pool := setupTestDB(t)

	t.Run("unauthenticated", func(t *testing.T) {
		handler := NewHandler(nil, slog.Default())

		req := httptest.NewRequest(
			http.MethodPost,
			"/api/v1/organizer-profiles",
			nil,
		)
		rec := httptest.NewRecorder()

		handler.CreateProfile(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected status %d, got %d", http.StatusUnauthorized, rec.Code)
		}
	})

	t.Run("creates profile and returns existing profile on repeat", func(t *testing.T) {
		mux, req, userID := setupAuthenticatedRequest(t, pool)

		// First request creates the profile.
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusCreated {
			t.Fatalf("expected status %d, got %d: %s",
				http.StatusCreated, rec.Code, rec.Body.String())
		}

		// Second request must return the existing profile.
		req2 := httptest.NewRequest(
			http.MethodPost,
			"/api/v1/organizer-profiles",
			nil,
		)
		req2.AddCookie(req.Cookies()[0])

		rec2 := httptest.NewRecorder()
		mux.ServeHTTP(rec2, req2)

		if rec2.Code != http.StatusOK {
			t.Fatalf("expected status %d, got %d: %s",
				http.StatusOK, rec2.Code, rec2.Body.String())
		}

		// Verify that only one profile exists.
		var count int
		err := pool.QueryRow(context.Background(), `
			SELECT count(*)
			FROM organizer_profiles
			WHERE user_id = $1
		`, userID).Scan(&count)
		if err != nil {
			t.Fatalf("failed to count organizer profiles: %v", err)
		}

		if count != 1 {
			t.Errorf("expected exactly 1 organizer profile, got %d", count)
		}
	})
}
