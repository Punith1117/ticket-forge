// Command test provisions a disposable single-container PostgreSQL 18 instance
// via testcontainers-go (supporting both Docker and Podman from the user's
// environment), applies Goose migrations to a global template database, and runs
// `go test` with all CLI arguments forwarded verbatim.
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Punith1117/ticket-forge/internal/database"
	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/testcontainers/testcontainers-go"
	_ "github.com/testcontainers/testcontainers-go/modules/podman"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

const (
	defaultPostgresImage = "postgres:18"
	defaultPostgresUser  = "ticketforge"
	defaultPostgresPass  = "ticketforge_test_password"
	defaultTemplateDB    = "ticketforge_test_template"
	defaultMigrationsDir = "db/migrations"
	cleanupTimeout       = 15 * time.Second
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if hasShortFlag(args) {
		return runGoTest(ctx, os.Environ(), args)
	}

	storageMode := os.Getenv("TEST_POSTGRES_STORAGE")
	if err := validateStorageMode(storageMode); err != nil {
		fmt.Fprintf(os.Stderr, "test runner: %v\n", err)
		return 1
	}

	image := envOrDefault("TEST_POSTGRES_IMAGE", defaultPostgresImage)
	templateDB := envOrDefault("TEST_POSTGRES_TEMPLATE_DB", defaultTemplateDB)
	migrationsDir := envOrDefault("TEST_POSTGRES_MIGRATIONS_DIR", defaultMigrationsDir)

	opts := buildPostgresOptions(storageMode)
	ctr, err := postgres.Run(ctx, image, opts...)
	if err != nil {
		fmt.Fprintf(os.Stderr, "test runner: failed to start postgres container: %v\n", err)
		return 1
	}
	defer terminateContainer(ctr)

	host, err := ctr.Host(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "test runner: failed to resolve container host: %v\n", err)
		return 1
	}

	mappedPort, err := ctr.MappedPort(ctx, "5432/tcp")
	if err != nil {
		fmt.Fprintf(os.Stderr, "test runner: failed to resolve container port: %v\n", err)
		return 1
	}

	cfg := database.Config{
		Host:     host,
		Port:     mappedPort.Port(),
		User:     defaultPostgresUser,
		Password: defaultPostgresPass,
		Database: "postgres",
		SSLMode:  "disable",
	}

	if err := prepareTemplateDB(ctx, cfg, templateDB, migrationsDir); err != nil {
		fmt.Fprintf(os.Stderr, "test runner: failed to prepare template database: %v\n", err)
		return 1
	}

	return runGoTest(ctx, buildTestEnv(os.Environ(), cfg, templateDB), args)
}

func validateStorageMode(mode string) error {
	switch mode {
	case "", "storage", "tmpfs":
		return nil
	default:
		return fmt.Errorf("unsupported TEST_POSTGRES_STORAGE=%q (expected empty, \"storage\", or \"tmpfs\")", mode)
	}
}

func buildPostgresOptions(storageMode string) []testcontainers.ContainerCustomizer {
	opts := []testcontainers.ContainerCustomizer{
		postgres.WithDatabase("postgres"),
		postgres.WithUsername(defaultPostgresUser),
		postgres.WithPassword(defaultPostgresPass),
		postgres.BasicWaitStrategies(),
		testcontainers.WithCmd("-c", "max_connections=200"),
	}

	if storageMode == "tmpfs" {
		opts = append(opts,
			testcontainers.WithEnv(map[string]string{"PGDATA": "/var/lib/postgresql/data"}),
			testcontainers.WithTmpfs(map[string]string{"/var/lib/postgresql/data": "rw,nosuid,nodev"}),
		)
	}

	return opts
}

func terminateContainer(ctr testcontainers.Container) {
	if ctr == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()

	if err := testcontainers.TerminateContainer(ctr); err != nil {
		fmt.Fprintf(os.Stderr, "test runner: failed to terminate postgres container: %v\n", err)
	}
	_ = ctx
}

func prepareTemplateDB(ctx context.Context, adminCfg database.Config, templateDB, migrationsDir string) error {
	conn, err := pgx.Connect(ctx, adminCfg.ConnectionString())
	if err != nil {
		return fmt.Errorf("connecting to maintenance db: %w", err)
	}

	createSQL := fmt.Sprintf("CREATE DATABASE %s", pgx.Identifier{templateDB}.Sanitize())
	if _, err := conn.Exec(ctx, createSQL); err != nil {
		_ = conn.Close(ctx)
		return fmt.Errorf("creating template database %q: %w", templateDB, err)
	}
	if err := conn.Close(ctx); err != nil {
		return fmt.Errorf("closing maintenance connection: %w", err)
	}

	templateCfg := adminCfg
	templateCfg.Database = templateDB

	sqlDB, err := sql.Open("pgx", templateCfg.ConnectionString())
	if err != nil {
		return fmt.Errorf("opening template database for migrations: %w", err)
	}

	if err := goose.SetDialect("postgres"); err != nil {
		_ = sqlDB.Close()
		return fmt.Errorf("setting goose dialect: %w", err)
	}

	absMigrations, err := filepath.Abs(migrationsDir)
	if err != nil {
		_ = sqlDB.Close()
		return fmt.Errorf("resolving migrations directory: %w", err)
	}

	if err := goose.UpContext(ctx, sqlDB, absMigrations); err != nil {
		_ = sqlDB.Close()
		return fmt.Errorf("applying goose migrations: %w", err)
	}

	// Close all template connections before tests begin cloning it.
	if err := sqlDB.Close(); err != nil {
		return fmt.Errorf("closing template migration pool: %w", err)
	}

	return nil
}

func hasShortFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if arg == "-short" || arg == "--short" || arg == "-short=true" || arg == "--short=true" {
			return true
		}
	}
	return false
}

func buildGoTestArgs(userArgs []string) []string {
	if len(userArgs) == 0 {
		return []string{"test", "./..."}
	}
	return append([]string{"test"}, userArgs...)
}

func buildTestEnv(baseEnv []string, cfg database.Config, templateDB string) []string {
	overrides := map[string]string{
		"POSTGRES_HOST":             cfg.Host,
		"POSTGRES_PORT":             cfg.Port,
		"POSTGRES_USER":             cfg.User,
		"POSTGRES_PASSWORD":         cfg.Password,
		"POSTGRES_DB":               cfg.Database,
		"POSTGRES_SSLMODE":          cfg.SSLMode,
		"TEST_POSTGRES_TEMPLATE_DB": templateDB,
	}

	env := make([]string, 0, len(baseEnv)+len(overrides))
	for _, entry := range baseEnv {
		key, _, ok := strings.Cut(entry, "=")
		if ok {
			if _, overridden := overrides[key]; overridden {
				continue
			}
		}
		env = append(env, entry)
	}
	for k, v := range overrides {
		env = append(env, k+"="+v)
	}
	return env
}

func runGoTest(ctx context.Context, env []string, userArgs []string) int {
	goArgs := buildGoTestArgs(userArgs)
	cmd := exec.CommandContext(ctx, "go", goArgs...)
	cmd.Env = env
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	}
	cmd.WaitDelay = 5 * time.Second

	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode()
		}
		if ctx.Err() != nil {
			return 130
		}
		fmt.Fprintf(os.Stderr, "test runner: failed to run go test: %v\n", err)
		return 1
	}

	return 0
}

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
