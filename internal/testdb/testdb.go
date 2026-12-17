// Package testdb provides isolated, ephemeral PostgreSQL databases for integration tests
// by cloning a pre-migrated template database.
package testdb

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Punith1117/ticket-forge/internal/database"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	maintenanceDB   = "postgres"
	maxIdentLen     = 63
	cloneMaxWait    = 10 * time.Second
	cloneBaseDelay  = 25 * time.Millisecond
	cloneMaxDelay   = 250 * time.Millisecond
	pgCodeObjInUse  = "55006"
	setupTimeout    = 15 * time.Second
	teardownTimeout = 5 * time.Second
)

var dbCounter atomic.Uint64

// New creates an isolated ephemeral PostgreSQL database for the test by cloning
// the template database configured via TEST_POSTGRES_TEMPLATE_DB,
// returns a connected *pgxpool.Pool, and registers t.Cleanup to close the pool and
// drop the ephemeral database.
func New(t *testing.T) *pgxpool.Pool {
	t.Helper()

	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	templateDB := os.Getenv("TEST_POSTGRES_TEMPLATE_DB")
	if templateDB == "" {
		t.Fatal("TEST_POSTGRES_TEMPLATE_DB must be set")
	}

	return NewWithTemplate(t, templateDB)
}

// NewWithTemplate creates an isolated ephemeral PostgreSQL database by cloning
// templateDB, returns a connected *pgxpool.Pool, and registers t.Cleanup to close
// the pool and drop the ephemeral database.
func NewWithTemplate(t *testing.T, templateDB string) *pgxpool.Pool {
	t.Helper()

	if testing.Short() {
		t.Skip("skipping integration test in short mode")
	}

	if templateDB == "" {
		t.Fatal("templateDB must not be empty")
	}

	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()

	baseCfg := database.ConfigFromEnv()
	dbName := uniqueDBName(t.Name())

	if err := cloneDatabase(ctx, baseCfg, templateDB, dbName); err != nil {
		t.Fatalf("testdb: failed to clone template %q into %q: %v", templateDB, dbName, err)
	}

	testCfg := baseCfg
	testCfg.Database = dbName
	if os.Getenv("POSTGRES_MIN_CONNS") == "" {
		testCfg.MinConns = 0
	}

	pool, err := database.NewPool(ctx, testCfg)
	if err != nil {
		dropCtx, dropCancel := context.WithTimeout(context.Background(), teardownTimeout)
		_ = dropDatabase(dropCtx, baseCfg, dbName)
		dropCancel()
		t.Fatalf("testdb: failed to connect to ephemeral database %q: %v", dbName, err)
	}

	t.Cleanup(func() {
		pool.Close()

		dropCtx, dropCancel := context.WithTimeout(context.Background(), teardownTimeout)
		defer dropCancel()

		if err := dropDatabase(dropCtx, baseCfg, dbName); err != nil {
			t.Logf("testdb: failed to drop ephemeral database %q: %v", dbName, err)
		}
	})

	return pool
}

func cloneDatabase(ctx context.Context, baseCfg database.Config, templateDB, dbName string) error {
	adminCfg := baseCfg
	adminCfg.Database = maintenanceDB

	conn, err := pgx.Connect(ctx, adminCfg.ConnectionString())
	if err != nil {
		return fmt.Errorf("connecting to maintenance database: %w", err)
	}
	defer conn.Close(ctx)

	query := fmt.Sprintf(
		"CREATE DATABASE %s TEMPLATE %s",
		pgx.Identifier{dbName}.Sanitize(),
		pgx.Identifier{templateDB}.Sanitize(),
	)

	deadline := time.Now().Add(cloneMaxWait)
	delay := cloneBaseDelay

	for attempt := 0; ; attempt++ {
		_, err = conn.Exec(ctx, query)
		if err == nil {
			return nil
		}
		if !isObjectInUseError(err) || time.Now().After(deadline) {
			return err
		}

		// Add jitter to desynchronize concurrent CREATE DATABASE ... TEMPLATE calls.
		jitter := time.Duration(rand.Int64N(int64(delay/2) + 1))
		wait := delay + jitter

		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting to retry clone after 55006: %w", ctx.Err())
		case <-time.After(wait):
		}

		delay = min(delay*2, cloneMaxDelay)
	}
}

func dropDatabase(ctx context.Context, baseCfg database.Config, dbName string) error {
	adminCfg := baseCfg
	adminCfg.Database = maintenanceDB

	conn, err := pgx.Connect(ctx, adminCfg.ConnectionString())
	if err != nil {
		return fmt.Errorf("connecting to maintenance database: %w", err)
	}
	defer conn.Close(ctx)

	query := fmt.Sprintf(
		"DROP DATABASE IF EXISTS %s WITH (FORCE)",
		pgx.Identifier{dbName}.Sanitize(),
	)
	_, err = conn.Exec(ctx, query)
	return err
}

func isObjectInUseError(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == pgCodeObjInUse
}

func uniqueDBName(testName string) string {
	seq := dbCounter.Add(1)
	suffix := fmt.Sprintf("_%d_%d", os.Getpid(), seq)

	sanitized := sanitizeIdentifier(testName)
	prefix := "tf_"
	maxBody := maxIdentLen - len(prefix) - len(suffix)
	if maxBody < 0 {
		maxBody = 0
	}
	if len(sanitized) > maxBody {
		sanitized = sanitized[:maxBody]
	}
	sanitized = strings.TrimRight(sanitized, "_")

	if sanitized == "" {
		return "tf" + suffix
	}
	return prefix + sanitized + suffix
}

func sanitizeIdentifier(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	lastUnderscore := false

	for _, r := range strings.ToLower(s) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastUnderscore = false
		case !lastUnderscore && b.Len() > 0:
			b.WriteByte('_')
			lastUnderscore = true
		}
	}

	return strings.Trim(b.String(), "_")
}
