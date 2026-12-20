// Command test provisions a disposable single-container PostgreSQL 18 instance
// via testcontainers-go (supporting both Docker and Podman from the user's
// environment), applies Goose migrations to a global template database, and runs
// `go test` with all CLI arguments forwarded verbatim.
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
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
	defaultPostgresImage   = "postgres:18"
	defaultPostgresUser    = "ticketforge"
	defaultPostgresPass    = "ticketforge_test_password"
	defaultTemplateDB      = "ticketforge_test_template"
	defaultMigrationsDir   = "db/migrations"
	defaultStorageMode     = "tmpfs"
	defaultPackageParallel = 4
	defaultTestParallel    = 4
	cleanupTimeout         = 15 * time.Second
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	goTestArgs, err := parseTestArgs(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "test runner: %v\n", err)
		return 2
	}

	if hasShortFlag(args) {
		return runGoTest(ctx, os.Environ(), goTestArgs)
	}

	storageMode := os.Getenv("TEST_POSTGRES_STORAGE")
	if err := validateStorageMode(storageMode); err != nil {
		fmt.Fprintf(os.Stderr, "test runner: %v\n", err)
		return 1
	}

	image := envOrDefault("TEST_POSTGRES_IMAGE", defaultPostgresImage)
	templateDB := envOrDefault("TEST_POSTGRES_TEMPLATE_DB", defaultTemplateDB)
	migrationsDir := envOrDefault("TEST_POSTGRES_MIGRATIONS_DIR", defaultMigrationsDir)
	telemetryDir := os.Getenv("TESTDB_TELEMETRY_DIR")

	effectiveStorage := storageMode
	if effectiveStorage == "" {
		effectiveStorage = defaultStorageMode
	}

	phases := runnerPhases{
		RunID:         os.Getenv("TESTDB_RUN_ID"),
		StorageMode:   effectiveStorage,
		PostgresImage: image,
	}

	opts := buildPostgresOptions(storageMode)
	if telemetryDir != "" {
		opts = append(opts, testcontainers.WithCmd("-c", "max_connections=200", "-c", "log_checkpoints=on", "-c", "log_lock_waits=on"))
	}

	containerStart := time.Now()
	ctr, err := postgres.Run(ctx, image, opts...)
	if err != nil {
		phases.ContainerStartMS = msPtr(time.Since(containerStart))
		phases.Cancelled = ctx.Err() != nil
		phases.CollectorErrors = append(phases.CollectorErrors, fmt.Sprintf("postgres.Run: %v", err))
		_ = writeRunnerPhases(telemetryDir, phases)
		fmt.Fprintf(os.Stderr, "test runner: failed to start postgres container: %v\n", err)
		return 1
	}

	var stopSampler func()
	var adminCfg database.Config
	var hasAdminCfg bool

	defer func() {
		if stopSampler != nil {
			stopSampler()
		}
		if telemetryDir != "" {
			if hasAdminCfg {
				if snap, snapErr := snapshotCheckpointer(context.Background(), adminCfg); snapErr != nil {
					phases.CollectorErrors = append(phases.CollectorErrors, fmt.Sprintf("checkpointer_after: %v", snapErr))
				} else {
					phases.CheckpointerAfter = snap
				}
			}
			digest, cErrs := collectContainerArtifacts(ctr, telemetryDir)
			if digest != "" {
				phases.PostgresDigest = digest
			}
			phases.CollectorErrors = append(phases.CollectorErrors, cErrs...)
			phases.Cancelled = phases.Cancelled || ctx.Err() != nil
			if wErr := writeRunnerPhases(telemetryDir, phases); wErr != nil {
				fmt.Fprintf(os.Stderr, "test runner: failed to write runner-phases.json: %v\n", wErr)
			}
		}
		terminateContainer(ctr)
	}()

	phases.ContainerID = ctr.GetContainerID()

	host, err := ctr.Host(ctx)
	if err != nil {
		phases.ContainerStartMS = msPtr(time.Since(containerStart))
		fmt.Fprintf(os.Stderr, "test runner: failed to resolve container host: %v\n", err)
		return 1
	}

	mappedPort, err := ctr.MappedPort(ctx, "5432/tcp")
	if err != nil {
		phases.ContainerStartMS = msPtr(time.Since(containerStart))
		fmt.Fprintf(os.Stderr, "test runner: failed to resolve container port: %v\n", err)
		return 1
	}
	phases.ContainerStartMS = msPtr(time.Since(containerStart))

	cfg := database.Config{
		Host:     host,
		Port:     mappedPort.Port(),
		User:     defaultPostgresUser,
		Password: defaultPostgresPass,
		Database: "postgres",
		SSLMode:  "disable",
	}
	adminCfg = cfg
	hasAdminCfg = true

	templateCreateDur, migrationDur, err := prepareTemplateDBWithTiming(ctx, cfg, templateDB, migrationsDir)
	phases.TemplateCreateMS = msPtr(templateCreateDur)
	phases.MigrationMS = msPtr(migrationDur)
	if err != nil {
		fmt.Fprintf(os.Stderr, "test runner: failed to prepare template database: %v\n", err)
		return 1
	}

	if telemetryDir != "" {
		if snap, snapErr := snapshotCheckpointer(ctx, cfg); snapErr != nil {
			phases.CollectorErrors = append(phases.CollectorErrors, fmt.Sprintf("checkpointer_before: %v", snapErr))
		} else {
			phases.CheckpointerBefore = snap
		}
		var sErr error
		stopSampler, sErr = startActivitySampler(ctx, cfg, telemetryDir)
		if sErr != nil {
			phases.CollectorErrors = append(phases.CollectorErrors, sErr.Error())
		}
	}

	goTestStart := time.Now()
	exitCode := runGoTest(ctx, buildTestEnv(os.Environ(), cfg, templateDB), goTestArgs)
	phases.GoTestMS = msPtr(time.Since(goTestStart))
	phases.ExitCode = intPtr(exitCode)
	return exitCode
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
	if storageMode == "" {
		storageMode = defaultStorageMode
	}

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

	if err := ctr.Terminate(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "test runner: failed to terminate postgres container: %v\n", err)
	}
}

func prepareTemplateDBWithTiming(ctx context.Context, adminCfg database.Config, templateDB, migrationsDir string) (time.Duration, time.Duration, error) {
	createStart := time.Now()
	conn, err := pgx.Connect(ctx, adminCfg.ConnectionString())
	if err != nil {
		return time.Since(createStart), 0, fmt.Errorf("connecting to maintenance db: %w", err)
	}

	createSQL := fmt.Sprintf("CREATE DATABASE %s", pgx.Identifier{templateDB}.Sanitize())
	if _, err := conn.Exec(ctx, createSQL); err != nil {
		_ = conn.Close(ctx)
		return time.Since(createStart), 0, fmt.Errorf("creating template database %q: %w", templateDB, err)
	}
	if err := conn.Close(ctx); err != nil {
		return time.Since(createStart), 0, fmt.Errorf("closing maintenance connection: %w", err)
	}
	createDur := time.Since(createStart)

	migStart := time.Now()
	templateCfg := adminCfg
	templateCfg.Database = templateDB

	sqlDB, err := sql.Open("pgx", templateCfg.ConnectionString())
	if err != nil {
		return createDur, time.Since(migStart), fmt.Errorf("opening template database for migrations: %w", err)
	}

	if err := goose.SetDialect("postgres"); err != nil {
		_ = sqlDB.Close()
		return createDur, time.Since(migStart), fmt.Errorf("setting goose dialect: %w", err)
	}

	absMigrations, err := filepath.Abs(migrationsDir)
	if err != nil {
		_ = sqlDB.Close()
		return createDur, time.Since(migStart), fmt.Errorf("resolving migrations directory: %w", err)
	}

	if err := goose.UpContext(ctx, sqlDB, absMigrations); err != nil {
		_ = sqlDB.Close()
		return createDur, time.Since(migStart), fmt.Errorf("applying goose migrations: %w", err)
	}

	// Close all template connections before tests begin cloning it.
	if err := sqlDB.Close(); err != nil {
		return createDur, time.Since(migStart), fmt.Errorf("closing template migration pool: %w", err)
	}

	return createDur, time.Since(migStart), nil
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

func parseTestArgs(args []string) ([]string, error) {
	concurrencyArgs, remainingArgs := splitConcurrencyFlags(args)

	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	packageParallel := fs.Int("p", defaultPackageParallel, "maximum number of packages to test concurrently")
	testParallel := fs.Int("parallel", defaultTestParallel, "maximum number of tests to run in parallel per test binary")

	if err := fs.Parse(concurrencyArgs); err != nil {
		return nil, err
	}
	if *packageParallel <= 0 {
		return nil, fmt.Errorf("-p must be greater than 0, got %d", *packageParallel)
	}
	if *testParallel <= 0 {
		return nil, fmt.Errorf("-parallel must be greater than 0, got %d", *testParallel)
	}

	return buildGoTestArgs(*packageParallel, *testParallel, remainingArgs), nil
}

func splitConcurrencyFlags(args []string) (concurrencyArgs, remainingArgs []string) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			remainingArgs = append(remainingArgs, args[i:]...)
			break
		}
		if isConcurrencyFlagWithValue(arg) {
			concurrencyArgs = append(concurrencyArgs, arg)
			continue
		}
		if isConcurrencyFlagName(arg) {
			concurrencyArgs = append(concurrencyArgs, arg)
			if i+1 < len(args) {
				i++
				concurrencyArgs = append(concurrencyArgs, args[i])
			}
			continue
		}
		remainingArgs = append(remainingArgs, arg)
	}
	return concurrencyArgs, remainingArgs
}

func isConcurrencyFlagName(arg string) bool {
	return arg == "-p" || arg == "--p" || arg == "-parallel" || arg == "--parallel"
}

func isConcurrencyFlagWithValue(arg string) bool {
	for _, prefix := range []string{"-p=", "--p=", "-parallel=", "--parallel="} {
		if strings.HasPrefix(arg, prefix) {
			return true
		}
	}
	return false
}

func buildGoTestArgs(packageParallel, testParallel int, userArgs []string) []string {
	goArgs := []string{
		"test",
		"-p", strconv.Itoa(packageParallel),
		"-parallel", strconv.Itoa(testParallel),
	}
	if len(userArgs) == 0 {
		return append(goArgs, "./...")
	}
	return append(goArgs, userArgs...)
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

func runGoTest(ctx context.Context, env []string, goArgs []string) int {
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
