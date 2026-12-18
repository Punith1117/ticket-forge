// Package runner executes the Ticket Forge test runner subprocess, streams output,
// and handles cross-platform cancellation without losing telemetry artifacts.
package runner

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Options configures a single test-runner subprocess execution.
type Options struct {
	RepoRoot        string
	RunnerBin       string
	RunDir          string
	RunID           string
	StorageMode     string
	PostgresImage   string
	PackageParallel int
	TestParallel    int
	TestPackages    []string
	StreamOutput    bool
}

// Result captures subprocess execution outcome and wall-clock timing.
type Result struct {
	StartedAt   time.Time
	EndedAt     time.Time
	WallClockMS float64
	ExitCode    int
	Cancelled   bool
	Err         error
}

// RunnerPhases mirrors the JSON emitted by cmd/test/telemetry.go.
type RunnerPhases struct {
	PostgresDigest   string   `json:"postgres_digest"`
	ContainerID      string   `json:"container_id"`
	ContainerStartMS *float64 `json:"container_start_ms"`
	TemplateCreateMS *float64 `json:"template_create_ms"`
	MigrationMS      *float64 `json:"migration_ms"`
	GoTestMS         *float64 `json:"go_test_ms"`
	ExitCode         *int     `json:"exit_code"`
	Cancelled        bool     `json:"cancelled"`
	CollectorErrors  []string `json:"collector_errors"`
}

// ProvisioningSummary aggregates counts from provisioning/*.jsonl.
type ProvisioningSummary struct {
	Total        int
	OK           int
	Fail         int
	PoolPingFail int
	TeardownFail int
}

// BuildTestRunner compiles ./cmd/test once into outBin so go run overhead
// does not pollute per-run measurements.
func BuildTestRunner(ctx context.Context, repoRoot, outBin string) error {
	cmd := exec.CommandContext(ctx, "go", "build", "-o", outBin, "./cmd/test")
	cmd.Dir = repoRoot
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("building cmd/test: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// ExecuteRun launches the compiled test runner binary with controlled flags and telemetry env.
func ExecuteRun(ctx context.Context, opts Options) Result {
	res := Result{StartedAt: time.Now().UTC()}

	stdoutFile, err := os.OpenFile(filepath.Join(opts.RunDir, "stdout.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		res.EndedAt = time.Now().UTC()
		res.WallClockMS = float64(res.EndedAt.Sub(res.StartedAt)) / float64(time.Millisecond)
		res.ExitCode = 1
		res.Err = fmt.Errorf("creating stdout.log: %w", err)
		return res
	}
	defer stdoutFile.Close()

	stderrFile, err := os.OpenFile(filepath.Join(opts.RunDir, "stderr.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		res.EndedAt = time.Now().UTC()
		res.WallClockMS = float64(res.EndedAt.Sub(res.StartedAt)) / float64(time.Millisecond)
		res.ExitCode = 1
		res.Err = fmt.Errorf("creating stderr.log: %w", err)
		return res
	}
	defer stderrFile.Close()

	args := []string{
		"-p", strconv.Itoa(opts.PackageParallel),
		"-parallel", strconv.Itoa(opts.TestParallel),
	}
	if len(opts.TestPackages) > 0 {
		args = append(args, opts.TestPackages...)
	} else {
		args = append(args, "./...")
	}

	cmd := exec.CommandContext(ctx, opts.RunnerBin, args...)
	cmd.Dir = opts.RepoRoot
	cmd.Env = buildRunnerEnv(os.Environ(), opts)
	configureProcessGroup(cmd)

	if opts.StreamOutput {
		cmd.Stdout = io.MultiWriter(os.Stdout, stdoutFile)
		cmd.Stderr = io.MultiWriter(os.Stderr, stderrFile)
	} else {
		cmd.Stdout = stdoutFile
		cmd.Stderr = stderrFile
	}

	runErr := cmd.Run()
	res.EndedAt = time.Now().UTC()
	res.WallClockMS = float64(res.EndedAt.Sub(res.StartedAt)) / float64(time.Millisecond)

	if runErr != nil {
		res.Err = runErr
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		} else {
			res.ExitCode = 1
		}
		if ctx.Err() != nil {
			res.Cancelled = true
			if res.ExitCode == 0 {
				res.ExitCode = 130
			}
		}
	}

	return res
}

func buildRunnerEnv(baseEnv []string, opts Options) []string {
	overrides := map[string]string{
		"TEST_POSTGRES_STORAGE": opts.StorageMode,
		"TESTDB_TELEMETRY_DIR":  opts.RunDir,
		"TESTDB_RUN_ID":         opts.RunID,
	}
	if opts.PostgresImage != "" {
		overrides["TEST_POSTGRES_IMAGE"] = opts.PostgresImage
	}

	env := make([]string, 0, len(baseEnv)+len(overrides))
	for _, entry := range baseEnv {
		k, _, ok := strings.Cut(entry, "=")
		if ok {
			if _, overridden := overrides[k]; overridden {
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

// ReadRunnerPhases loads runner-phases.json if present.
func ReadRunnerPhases(runDir string) (*RunnerPhases, error) {
	data, err := os.ReadFile(filepath.Join(runDir, "runner-phases.json"))
	if err != nil {
		return nil, err
	}
	var p RunnerPhases
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// SummarizeProvisioning scans provisioning/*.jsonl and returns event counts.
func SummarizeProvisioning(runDir string) (*ProvisioningSummary, error) {
	provDir := filepath.Join(runDir, "provisioning")
	entries, err := os.ReadDir(provDir)
	if err != nil {
		return nil, err
	}

	var sum ProvisioningSummary
	type minEvent struct {
		EventType     string `json:"event_type"`
		Success       bool   `json:"success"`
		ErrorCategory string `json:"error_category"`
	}

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		f, fErr := os.Open(filepath.Join(provDir, e.Name()))
		if fErr != nil {
			return nil, fErr
		}
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var ev minEvent
			if err := json.Unmarshal([]byte(line), &ev); err != nil {
				continue
			}
			switch ev.EventType {
			case "provision":
				sum.Total++
				if ev.Success {
					sum.OK++
				} else {
					sum.Fail++
					if strings.HasPrefix(ev.ErrorCategory, "pool") {
						sum.PoolPingFail++
					}
				}
			case "teardown":
				if !ev.Success {
					sum.TeardownFail++
				}
			}
		}
		_ = f.Close()
	}
	return &sum, nil
}
