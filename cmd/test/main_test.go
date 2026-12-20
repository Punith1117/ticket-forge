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
	if defaultReq.Tmpfs["/var/lib/postgresql/data"] == "" {
		t.Fatalf("expected tmpfs mount for /var/lib/postgresql/data in default mode, got %v", defaultReq.Tmpfs)
	}
	if defaultReq.Env["PGDATA"] != "/var/lib/postgresql/data" {
		t.Fatalf("expected PGDATA=/var/lib/postgresql/data in default mode, got %q", defaultReq.Env["PGDATA"])
	}

	storageReq := &testcontainers.GenericContainerRequest{}
	for _, opt := range buildPostgresOptions("storage") {
		if err := opt.Customize(storageReq); err != nil {
			t.Fatalf("storage Customize failed: %v", err)
		}
	}
	if len(storageReq.Tmpfs) != 0 {
		t.Fatalf("did not expect tmpfs mounts in storage mode, got %v", storageReq.Tmpfs)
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

func TestParseTestArgs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		args []string
		want []string
	}{
		{
			name: "defaults when no args",
			args: nil,
			want: []string{"test", "-p", "4", "-parallel", "4", "./..."},
		},
		{
			name: "override both without package pattern",
			args: []string{"-p", "2", "-parallel", "8"},
			want: []string{"test", "-p", "2", "-parallel", "8", "./..."},
		},
		{
			name: "override with equals syntax and forwarded flags",
			args: []string{"-p=2", "--parallel=8", "-race", "./..."},
			want: []string{"test", "-p", "2", "-parallel", "8", "-race", "./..."},
		},
		{
			name: "forwarded flags use defaults",
			args: []string{"-race", "-run", "TestBooking", "./internal/booking/..."},
			want: []string{"test", "-p", "4", "-parallel", "4", "-race", "-run", "TestBooking", "./internal/booking/..."},
		},
		{
			name: "preserves concurrency flags after double dash",
			args: []string{"./...", "--", "-p", "1"},
			want: []string{"test", "-p", "4", "-parallel", "4", "./...", "--", "-p", "1"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseTestArgs(tc.args)
			if err != nil {
				t.Fatalf("parseTestArgs(%v) unexpected error: %v", tc.args, err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("parseTestArgs(%v) = %v, want %v", tc.args, got, tc.want)
			}
		})
	}
}

func TestParseTestArgsErrors(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{"-p"},
		{"-p", "abc"},
		{"-p", "0"},
		{"-parallel", "0"},
	} {
		if _, err := parseTestArgs(args); err == nil {
			t.Fatalf("expected error for args %v", args)
		}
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
