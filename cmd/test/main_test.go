package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/Punith1117/ticket-forge/internal/database"
	"github.com/testcontainers/testcontainers-go"
)

func TestValidateStorageMode(t *testing.T) {
	t.Parallel()

	for _, valid := range []string{"", "storage", "tmpfs"} {
		if err := validateStorageMode(valid); err != nil {
			t.Fatalf("expected storage mode %q to be valid, got %v", valid, err)
		}
	}

	if err := validateStorageMode("invalid"); err == nil {
		t.Fatal("expected error for invalid storage mode")
	}
}

func TestBuildPostgresOptions(t *testing.T) {
	t.Parallel()

	defaultReq := &testcontainers.GenericContainerRequest{}
	for _, opt := range buildPostgresOptions("") {
		if err := opt.Customize(defaultReq); err != nil {
			t.Fatalf("default Customize failed: %v", err)
		}
	}
	if len(defaultReq.Tmpfs) != 0 {
		t.Fatalf("did not expect tmpfs mounts in default storage mode, got %v", defaultReq.Tmpfs)
	}

	tmpfsReq := &testcontainers.GenericContainerRequest{}
	for _, opt := range buildPostgresOptions("tmpfs") {
		if err := opt.Customize(tmpfsReq); err != nil {
			t.Fatalf("tmpfs Customize failed: %v", err)
		}
	}
	if tmpfsReq.Tmpfs["/var/lib/postgresql/data"] == "" {
		t.Fatalf("expected tmpfs mount for /var/lib/postgresql/data, got %v", tmpfsReq.Tmpfs)
	}
	if tmpfsReq.Env["PGDATA"] != "/var/lib/postgresql/data" {
		t.Fatalf("expected PGDATA=/var/lib/postgresql/data, got %q", tmpfsReq.Env["PGDATA"])
	}
}

func TestBuildGoTestArgs(t *testing.T) {
	t.Parallel()

	if got := buildGoTestArgs(nil); !slices.Equal(got, []string{"test", "./..."}) {
		t.Fatalf("buildGoTestArgs(nil) = %v, want [test ./...]", got)
	}

	forwarded := []string{"-race", "-run", "TestBooking", "./internal/booking/..."}
	want := []string{"test", "-race", "-run", "TestBooking", "./internal/booking/..."}
	if got := buildGoTestArgs(forwarded); !slices.Equal(got, want) {
		t.Fatalf("buildGoTestArgs(%v) = %v, want %v", forwarded, got, want)
	}
}

func TestBuildTestEnvOverrides(t *testing.T) {
	t.Parallel()

	base := []string{
		"PATH=/usr/bin",
		"POSTGRES_PORT=5433",
		"TEST_POSTGRES_TEMPLATE_DB=old_template",
	}
	cfg := database.Config{
		Host:     "127.0.0.1",
		Port:     "49152",
		User:     "ticketforge",
		Password: "secret",
		Database: "postgres",
		SSLMode:  "disable",
	}

	env := buildTestEnv(base, cfg, "ticketforge_test_template")

	joined := strings.Join(env, "\n")
	if strings.Contains(joined, "POSTGRES_PORT=5433") {
		t.Fatal("expected old POSTGRES_PORT to be overridden")
	}
	if !slices.Contains(env, "POSTGRES_PORT=49152") {
		t.Fatal("expected POSTGRES_PORT=49152 in env")
	}
	if !slices.Contains(env, "TEST_POSTGRES_TEMPLATE_DB=ticketforge_test_template") {
		t.Fatal("expected TEST_POSTGRES_TEMPLATE_DB in env")
	}
	if !slices.Contains(env, "PATH=/usr/bin") {
		t.Fatal("expected unrelated env vars to be preserved")
	}
}

func TestHasShortFlag(t *testing.T) {
	t.Parallel()

	cases := []struct {
		args []string
		want bool
	}{
		{args: nil, want: false},
		{args: []string{"-race", "./..."}, want: false},
		{args: []string{"-short", "./..."}, want: true},
		{args: []string{"--short", "./..."}, want: true},
		{args: []string{"-race", "-short=true", "./..."}, want: true},
		{args: []string{"--short=true"}, want: true},
		{args: []string{"-short=false", "./..."}, want: false},
		{args: []string{"./...", "--", "-short"}, want: false},
	}

	for _, tc := range cases {
		if got := hasShortFlag(tc.args); got != tc.want {
			t.Fatalf("hasShortFlag(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}
}
