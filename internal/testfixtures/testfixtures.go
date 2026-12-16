// Package testfixtures provides customizable test builders and fixtures for core
// TicketForge database entities. Builders work with both *pgxpool.Pool and pgx.Tx
// via the DBTX interface and automatically provision missing parent entities
// with sensible defaults unless explicitly overridden.
package testfixtures

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// DBTX is the minimal database interface satisfied by *pgxpool.Pool, *pgx.Conn,
// and pgx.Tx.
type DBTX interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// SeedVenues applies the deterministic platform-managed venue seeds from
// db/seeds/001_venues.sql idempotently.
func SeedVenues(t *testing.T, ctx context.Context, db DBTX) {
	t.Helper()

	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("testfixtures: failed to resolve caller path for venue seeds")
	}

	seedPath := filepath.Join(filepath.Dir(file), "..", "..", "db", "seeds", "001_venues.sql")
	seedSQL, err := os.ReadFile(seedPath)
	if err != nil {
		t.Fatalf("testfixtures: failed to read venue seeds from %s: %v", seedPath, err)
	}

	if _, err := db.Exec(ctx, string(seedSQL)); err != nil {
		t.Fatalf("testfixtures: failed to apply venue seeds: %v", err)
	}
}

// uniqueSuffix returns a short unique suffix for default test values.
func uniqueSuffix() string {
	return uuid.NewString()
}

// defaultOrderRef returns a unique order reference for simulated payments.
func defaultOrderRef(id string) string {
	return fmt.Sprintf("ord_%s", id)
}

// nowUTC returns the current UTC timestamp.
func nowUTC() time.Time {
	return time.Now().UTC()
}
