// Command experiment orchestrates reproducible integration-test experiments,
// collecting raw telemetry, container logs, and provenance manifests.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Punith1117/ticket-forge/experiments/integration-test-storage/internal/artifacts"
	"github.com/Punith1117/ticket-forge/experiments/integration-test-storage/internal/collector"
	"github.com/Punith1117/ticket-forge/experiments/integration-test-storage/internal/config"
	"github.com/Punith1117/ticket-forge/experiments/integration-test-storage/internal/preflight"
	"github.com/Punith1117/ticket-forge/experiments/integration-test-storage/internal/runner"
)

const (
	defaultConfigPath = "experiments/integration-test-storage/config/configurations.json"
	defaultRawOutDir  = "experiments/integration-test-storage/results/raw"
)

func main() {
	os.Exit(runCLI(os.Args[1:]))
}

func runCLI(args []string) int {
	if len(args) == 0 {
		printUsage()
		return 2
	}

	switch args[0] {
	case "run":
		return cmdRun(args[1:])
	case "list":
		return cmdList(args[1:])
	case "validate":
		return cmdValidate(args[1:])
	case "-h", "--help", "help":
		printUsage()
		return 0
	default:
		fmt.Fprintf(os.Stderr, "experiment: unknown subcommand %q\n\n", args[0])
		printUsage()
		return 2
	}
}

func printUsage() {
	fmt.Fprintln(os.Stderr, `Usage: experiment <subcommand> [flags]

Subcommands:
  run        Execute an experiment configuration or ad-hoc matrix
  list       List named experiment configurations
  validate   Run preflight checks or validate raw artifact directories`)
}

func cmdList(args []string) int {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	cfgPath := fs.String("config-file", defaultConfigPath, "Path to configurations.json")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	exps, err := config.LoadConfigurations(*cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "list: %v\n", err)
		return 1
	}

	for id, exp := range exps {
		fmt.Printf("%-28s storage=%v pkg_p=%v test_p=%v reps=%d warmup=%d order=%s\n",
			id, exp.Matrix.StorageModes, exp.Matrix.PackageParallel, exp.Matrix.TestParallel,
			exp.Matrix.Repetitions, exp.Matrix.WarmupRuns, exp.Matrix.Order)
		if exp.Description != "" {
			fmt.Printf("  %s\n", exp.Description)
		}
	}
	return 0
}

func cmdValidate(args []string) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	preflightOnly := fs.Bool("preflight-only", false, "Run environment preflight checks only")
	runDir := fs.String("run-dir", "", "Validate a single raw run directory")
	expDir := fs.String("experiment-dir", "", "Validate all run directories inside an experiment directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *preflightOnly || (*runDir == "" && *expDir == "") {
		repoRoot, err := findRepoRoot()
		if err != nil {
			fmt.Fprintf(os.Stderr, "validate: %v\n", err)
			return 1
		}
		rep := preflight.Check(ctx, repoRoot)
		b, _ := json.MarshalIndent(rep, "", "  ")
		fmt.Println(string(b))
		if len(rep.Errors) > 0 {
			return 1
		}
		return 0
	}

	if *runDir != "" {
		res := artifacts.ValidateRunDir(*runDir)
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
		if !res.Valid {
			return 1
		}
		return 0
	}

	entries, err := os.ReadDir(*expDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "validate: reading %q: %v\n", *expDir, err)
		return 1
	}

	allValid := true
	var results []artifacts.ValidationResult
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		res := artifacts.ValidateRunDir(filepath.Join(*expDir, e.Name()))
		if !res.Valid {
			allValid = false
		}
		results = append(results, res)
	}
	b, _ := json.MarshalIndent(results, "", "  ")
	fmt.Println(string(b))
	if !allValid {
		return 1
	}
	return 0
}

func cmdRun(args []string) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	cfgFile := fs.String("config-file", defaultConfigPath, "Path to configurations.json")
	cfgName := fs.String("config", "", "Named experiment configuration from configurations.json")
	storage := fs.String("storage", "storage", "Storage mode: storage or tmpfs (used when --config is unset)")
	pkgParallel := fs.Int("package-parallel", 2, "go test -p value (used when --config is unset)")
	testParallel := fs.Int("test-parallel", 4, "go test -parallel value (used when --config is unset)")
	reps := fs.Int("repetitions", 1, "Number of measured repetitions (used when --config is unset)")
	warmup := fs.Int("warmup", 0, "Number of discarded warm-up runs per cell")
	seed := fs.Int64("seed", 0, "PRNG seed for random order (0 = time-based)")
	order := fs.String("order", "alternate", "Execution order: sequential, alternate, or random")
	outDir := fs.String("out-dir", defaultRawOutDir, "Base directory for raw artifacts")
	dryRun := fs.Bool("dry-run", false, "Print resolved schedule and preflight without executing tests")
	stream := fs.Bool("stream", true, "Stream test runner stdout/stderr to terminal while logging")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	repoRoot, err := findRepoRoot()
	if err != nil {
		fmt.Fprintf(os.Stderr, "run: %v\n", err)
		return 1
	}

	expCfg, err := resolveExperimentConfig(*cfgFile, *cfgName, *storage, *pkgParallel, *testParallel, *reps, *warmup, *seed, *order)
	if err != nil {
		fmt.Fprintf(os.Stderr, "run: %v\n", err)
		return 1
	}

	schedule, effectiveSeed, err := config.BuildSchedule(expCfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "run: invalid configuration: %v\n", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pre := preflight.Check(ctx, repoRoot)
	if len(pre.Errors) > 0 {
		fmt.Fprintf(os.Stderr, "run: preflight failed:\n  - %s\n", strings.Join(pre.Errors, "\n  - "))
		return 1
	}
	for _, w := range pre.Warnings {
		fmt.Fprintf(os.Stderr, "run: preflight warning: %s\n", w)
	}

	if *dryRun {
		summary := map[string]any{
			"experiment_id":  expCfg.ExperimentID,
			"effective_seed": effectiveSeed,
			"total_runs":     len(schedule),
			"schedule":       schedule,
			"preflight":      pre,
		}
		b, _ := json.MarshalIndent(summary, "", "  ")
		fmt.Println(string(b))
		return 0
	}

	tmpBinDir, err := os.MkdirTemp("", "tf-experiment-bin-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "run: creating temp bin dir: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpBinDir)

	runnerBin := filepath.Join(tmpBinDir, "tf-test")
	fmt.Printf("Building cmd/test runner...\n")
	if err := runner.BuildTestRunner(ctx, repoRoot, runnerBin); err != nil {
		fmt.Fprintf(os.Stderr, "run: %v\n", err)
		return 1
	}

	absOutDir := *outDir
	if !filepath.IsAbs(absOutDir) {
		absOutDir = filepath.Join(repoRoot, absOutDir)
	}

	expManifestPath := filepath.Join(absOutDir, expCfg.ExperimentID, "experiment-manifest.json")
	_ = os.MkdirAll(filepath.Dir(expManifestPath), 0o755)
	_ = artifacts.WriteJSONAtomic(expManifestPath, map[string]any{
		"schema_version": artifacts.SchemaVersion,
		"experiment_id":  expCfg.ExperimentID,
		"description":    expCfg.Description,
		"effective_seed": effectiveSeed,
		"created_at":     time.Now().UTC().Format(time.RFC3339Nano),
		"controlled":     expCfg.Controlled,
		"matrix":         expCfg.Matrix,
		"schedule":       schedule,
		"preflight":      pre,
	})

	overallExit := 0
	for _, spec := range schedule {
		if ctx.Err() != nil {
			fmt.Fprintf(os.Stderr, "run: interrupted, stopping remaining scheduled runs\n")
			overallExit = 130
			break
		}

		fmt.Printf("\n[%d/%d] storage=%s pkg_p=%d test_p=%d warmup=%v\n",
			spec.Index, len(schedule), spec.StorageMode, spec.PackageParallel, spec.TestParallel, spec.IsWarmup)

		runExit := executeSingleRun(ctx, repoRoot, runnerBin, absOutDir, expCfg, spec, pre, *stream)
		if runExit != 0 {
			overallExit = runExit
		}

		if spec.Index < len(schedule) && expCfg.Matrix.CooldownSeconds > 0 && ctx.Err() == nil {
			select {
			case <-ctx.Done():
			case <-time.After(time.Duration(expCfg.Matrix.CooldownSeconds) * time.Second):
			}
		}
	}

	return overallExit
}

func executeSingleRun(
	ctx context.Context,
	repoRoot, runnerBin, absOutDir string,
	expCfg config.ExperimentConfig,
	spec config.RunSpec,
	pre preflight.Report,
	stream bool,
) int {
	runID, err := artifacts.NewRunID()
	if err != nil {
		fmt.Fprintf(os.Stderr, "run: %v\n", err)
		return 1
	}

	runDir, err := artifacts.CreateRunDir(absOutDir, expCfg.ExperimentID, runID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "run: %v\n", err)
		return 1
	}

	var runLog strings.Builder
	fmt.Fprintf(&runLog, "run_id=%s experiment_id=%s started_at=%s\n", runID, expCfg.ExperimentID, time.Now().UTC().Format(time.RFC3339Nano))

	if err := artifacts.WriteJSONAtomic(filepath.Join(runDir, "config.json"), map[string]any{
		"schema_version": artifacts.SchemaVersion,
		"run_id":         runID,
		"experiment_id":  expCfg.ExperimentID,
		"spec":           spec,
		"controlled":     expCfg.Controlled,
	}); err != nil {
		fmt.Fprintf(&runLog, "write config.json error: %v\n", err)
	}

	availBefore := preflight.AvailRAMNow()
	var collectorErrs []string

	stopRes, resErr := collector.StartResourceSampler(ctx, pre.ContainerRuntime, filepath.Join(runDir, "resource-metrics.jsonl"))
	if resErr != nil {
		collectorErrs = append(collectorErrs, fmt.Sprintf("resource sampler: %v", resErr))
		fmt.Fprintf(&runLog, "resource sampler start error: %v\n", resErr)
	}

	res := runner.ExecuteRun(ctx, runner.Options{
		RepoRoot:        repoRoot,
		RunnerBin:       runnerBin,
		RunDir:          runDir,
		RunID:           runID,
		StorageMode:     spec.StorageMode,
		PostgresImage:   expCfg.Controlled.PostgresImage,
		PackageParallel: spec.PackageParallel,
		TestParallel:    spec.TestParallel,
		TestPackages:    expCfg.Controlled.TestPackages,
		StreamOutput:    stream,
	})

	var peakMem *uint64
	if stopRes != nil {
		peakMem = stopRes()
	}

	pgLogPath := filepath.Join(runDir, "postgres.log")
	if _, statErr := os.Stat(pgLogPath); statErr == nil {
		if cpErr := collector.ParsePostgresCheckpoints(pgLogPath, filepath.Join(runDir, "checkpoints.jsonl")); cpErr != nil {
			collectorErrs = append(collectorErrs, fmt.Sprintf("checkpoint parser: %v", cpErr))
			fmt.Fprintf(&runLog, "checkpoint parser error: %v\n", cpErr)
		}
	}

	phases, phasesErr := runner.ReadRunnerPhases(runDir)
	if phasesErr != nil {
		collectorErrs = append(collectorErrs, fmt.Sprintf("runner-phases.json: %v", phasesErr))
	} else {
		collectorErrs = append(collectorErrs, phases.CollectorErrors...)
	}

	provSum, provErr := runner.SummarizeProvisioning(runDir)
	if provErr != nil {
		collectorErrs = append(collectorErrs, fmt.Sprintf("provisioning summary: %v", provErr))
	}

	missing := findMissingArtifacts(runDir)
	exitCode := res.ExitCode

	manifest := artifacts.RunManifest{
		SchemaVersion:           artifacts.SchemaVersion,
		RunID:                   runID,
		ExperimentID:            expCfg.ExperimentID,
		IsWarmup:                spec.IsWarmup,
		StorageMode:             spec.StorageMode,
		GitCommit:               pre.GitCommit,
		GitTag:                  pre.GitTag,
		GitDirty:                pre.GitDirty,
		GoVersion:               pre.GoVersion,
		PostgresImage:           expCfg.Controlled.PostgresImage,
		ContainerRuntime:        pre.ContainerRuntime,
		ContainerRuntimeVersion: pre.ContainerRuntimeVersion,
		PodmanStorageDriver:     pre.PodmanStorageDriver,
		PodmanGraphRoot:         pre.PodmanGraphRoot,
		HostOS:                  pre.HostOS,
		KernelVersion:           pre.KernelVersion,
		CPUModel:                pre.CPUModel,
		PhysicalCores:           pre.PhysicalCores,
		LogicalCPUs:             pre.LogicalCPUs,
		TotalRAMBytes:           pre.TotalRAMBytes,
		AvailRAMBeforeBytes:     availBefore,
		PackageParallel:         spec.PackageParallel,
		TestParallel:            spec.TestParallel,
		EffectiveTimeouts: map[string]int{
			"setup_s":    expCfg.Controlled.SetupTimeoutS,
			"ping_s":     expCfg.Controlled.PingTimeoutS,
			"teardown_s": expCfg.Controlled.TeardownTimeoutS,
		},
		EffectivePool: map[string]int{
			"max_conns":       expCfg.Controlled.PoolMaxConns,
			"min_conns":       expCfg.Controlled.PoolMinConns,
			"max_connections": expCfg.Controlled.MaxConnections,
		},
		StartedAt:             res.StartedAt.Format(time.RFC3339Nano),
		EndedAt:               res.EndedAt.Format(time.RFC3339Nano),
		WallClockMS:           res.WallClockMS,
		ExitCode:              &exitCode,
		Cancelled:             res.Cancelled,
		PeakContainerMemBytes: peakMem,
		CollectorErrors:       collectorErrs,
		MissingArtifacts:      missing,
	}

	if phases != nil {
		manifest.PostgresDigest = phases.PostgresDigest
		manifest.ContainerStartMS = phases.ContainerStartMS
		manifest.TemplateCreateMS = phases.TemplateCreateMS
		manifest.MigrationMS = phases.MigrationMS
		manifest.GoTestMS = phases.GoTestMS
		manifest.Cancelled = manifest.Cancelled || phases.Cancelled
	}
	if provSum != nil {
		manifest.ProvisioningTotal = &provSum.Total
		manifest.ProvisioningOK = &provSum.OK
		manifest.ProvisioningFail = &provSum.Fail
		manifest.PoolPingFail = &provSum.PoolPingFail
		manifest.TeardownFail = &provSum.TeardownFail
	}

	fmt.Fprintf(&runLog, "ended_at=%s wall_clock_ms=%.2f exit_code=%d cancelled=%v\n",
		manifest.EndedAt, manifest.WallClockMS, exitCode, manifest.Cancelled)
	_ = os.WriteFile(filepath.Join(runDir, "run.log"), []byte(runLog.String()), 0o644)

	if err := artifacts.WriteJSONAtomic(filepath.Join(runDir, "manifest.json"), manifest); err != nil {
		fmt.Fprintf(os.Stderr, "run: writing manifest.json: %v\n", err)
	}
	if err := artifacts.WriteChecksums(runDir); err != nil {
		fmt.Fprintf(os.Stderr, "run: writing checksums.txt: %v\n", err)
	}

	fmt.Printf("Run %s finished: exit=%d wall=%.1fms dir=%s\n", runID, exitCode, res.WallClockMS, runDir)
	return exitCode
}

func findMissingArtifacts(runDir string) []string {
	expected := []string{
		"runner-phases.json",
		"activity.jsonl",
		"postgres.log",
		"container-inspect.json",
		"checkpoints.jsonl",
		"resource-metrics.jsonl",
	}
	var missing []string
	for _, name := range expected {
		if _, err := os.Stat(filepath.Join(runDir, name)); err != nil {
			missing = append(missing, name)
		}
	}
	if _, err := os.Stat(filepath.Join(runDir, "provisioning")); err != nil {
		missing = append(missing, "provisioning/")
	}
	return missing
}

func resolveExperimentConfig(cfgFile, cfgName, storage string, pkgP, testP, reps, warmup int, seed int64, order string) (config.ExperimentConfig, error) {
	if cfgName != "" {
		exps, err := config.LoadConfigurations(cfgFile)
		if err != nil {
			return config.ExperimentConfig{}, err
		}
		exp, ok := exps[cfgName]
		if !ok {
			return config.ExperimentConfig{}, fmt.Errorf("experiment %q not found in %s", cfgName, cfgFile)
		}
		return exp, nil
	}

	return config.ExperimentConfig{
		ExperimentID:  fmt.Sprintf("adhoc-%s-p%d-par%d", storage, pkgP, testP),
		Description:   "Ad-hoc CLI experiment run",
		SchemaVersion: config.SchemaVersion,
		Controlled:    config.DefaultControlled(),
		Matrix: config.MatrixConfig{
			StorageModes:    []string{storage},
			PackageParallel: []int{pkgP},
			TestParallel:    []int{testP},
			WarmupRuns:      warmup,
			Repetitions:     reps,
			Order:           order,
			Seed:            seed,
		},
	}, nil
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("could not find go.mod in parent directories")
		}
		dir = parent
	}
}
