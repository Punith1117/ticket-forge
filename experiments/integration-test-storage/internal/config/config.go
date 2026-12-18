// Package config loads, validates, and schedules experiment configurations.
package config

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"time"
)

const SchemaVersion = "1.0"

// ConfigFile is the top-level structure of config/configurations.json.
type ConfigFile struct {
	SchemaVersion string                      `json:"schema_version"`
	Experiments   map[string]ExperimentConfig `json:"experiments"`
}

// ExperimentConfig defines a single named experiment configuration.
type ExperimentConfig struct {
	ExperimentID  string           `json:"experiment_id"`
	Description   string           `json:"description"`
	SchemaVersion string           `json:"schema_version"`
	Controlled    ControlledConfig `json:"controlled"`
	Matrix        MatrixConfig     `json:"matrix"`
}

// ControlledConfig records the fixed parameters held constant across runs.
type ControlledConfig struct {
	PostgresImage    string   `json:"postgres_image"`
	MaxConnections   int      `json:"max_connections"`
	PoolMaxConns     int      `json:"pool_max_conns"`
	PoolMinConns     int      `json:"pool_min_conns"`
	SetupTimeoutS    int      `json:"setup_timeout_s"`
	PingTimeoutS     int      `json:"ping_timeout_s"`
	TeardownTimeoutS int      `json:"teardown_timeout_s"`
	TestPackages     []string `json:"test_packages"`
}

// MatrixConfig defines the independent variables and repetition schedule.
type MatrixConfig struct {
	StorageModes    []string `json:"storage_modes"`
	PackageParallel []int    `json:"package_parallel"`
	TestParallel    []int    `json:"test_parallel"`
	WarmupRuns      int      `json:"warmup_runs"`
	Repetitions     int      `json:"repetitions"`
	Order           string   `json:"order"`
	Seed            int64    `json:"seed"`
	CooldownSeconds int      `json:"cooldown_seconds"`
}

// RunSpec represents a single scheduled execution in an experiment.
type RunSpec struct {
	Index           int    `json:"index"`
	IsWarmup        bool   `json:"is_warmup"`
	StorageMode     string `json:"storage_mode"`
	PackageParallel int    `json:"package_parallel"`
	TestParallel    int    `json:"test_parallel"`
}

// DefaultControlled returns Ticket Forge's baseline controlled parameters.
func DefaultControlled() ControlledConfig {
	return ControlledConfig{
		PostgresImage:    "postgres:18",
		MaxConnections:   200,
		PoolMaxConns:     25,
		PoolMinConns:     0,
		SetupTimeoutS:    15,
		PingTimeoutS:     5,
		TeardownTimeoutS: 5,
		TestPackages:     []string{"./..."},
	}
}

// LoadConfigurations reads named experiment configurations from a JSON file.
func LoadConfigurations(path string) (map[string]ExperimentConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading config file %q: %w", path, err)
	}

	var cf ConfigFile
	if err := json.Unmarshal(data, &cf); err != nil {
		return nil, fmt.Errorf("parsing config file %q: %w", path, err)
	}

	for id, exp := range cf.Experiments {
		if exp.ExperimentID == "" {
			exp.ExperimentID = id
		}
		if exp.SchemaVersion == "" {
			exp.SchemaVersion = SchemaVersion
		}
		if len(exp.Controlled.TestPackages) == 0 {
			exp.Controlled.TestPackages = []string{"./..."}
		}
		cf.Experiments[id] = exp
	}

	return cf.Experiments, nil
}

// Validate checks that an ExperimentConfig has valid storage modes, concurrency, and ordering.
func Validate(cfg ExperimentConfig) error {
	if cfg.ExperimentID == "" {
		return fmt.Errorf("experiment_id must not be empty")
	}
	if len(cfg.Matrix.StorageModes) == 0 {
		return fmt.Errorf("matrix.storage_modes must not be empty")
	}
	for _, m := range cfg.Matrix.StorageModes {
		if m != "storage" && m != "tmpfs" {
			return fmt.Errorf("unsupported storage mode %q (expected \"storage\" or \"tmpfs\")", m)
		}
	}
	if len(cfg.Matrix.PackageParallel) == 0 {
		return fmt.Errorf("matrix.package_parallel must not be empty")
	}
	for _, p := range cfg.Matrix.PackageParallel {
		if p < 1 {
			return fmt.Errorf("package_parallel must be >= 1, got %d", p)
		}
	}
	if len(cfg.Matrix.TestParallel) == 0 {
		return fmt.Errorf("matrix.test_parallel must not be empty")
	}
	for _, p := range cfg.Matrix.TestParallel {
		if p < 1 {
			return fmt.Errorf("test_parallel must be >= 1, got %d", p)
		}
	}
	if cfg.Matrix.WarmupRuns < 0 {
		return fmt.Errorf("warmup_runs must be >= 0, got %d", cfg.Matrix.WarmupRuns)
	}
	if cfg.Matrix.Repetitions < 1 {
		return fmt.Errorf("repetitions must be >= 1, got %d", cfg.Matrix.Repetitions)
	}
	switch cfg.Matrix.Order {
	case "", "sequential", "alternate", "random":
	default:
		return fmt.Errorf("unsupported order %q (expected sequential, alternate, or random)", cfg.Matrix.Order)
	}
	return nil
}

// BuildSchedule expands the experiment matrix into an ordered slice of RunSpecs
// and returns the effective PRNG seed used for randomization.
func BuildSchedule(cfg ExperimentConfig) ([]RunSpec, int64, error) {
	if err := Validate(cfg); err != nil {
		return nil, 0, err
	}

	type cell struct {
		storage string
		pkgP    int
		testP   int
	}
	var cells []cell
	for _, s := range cfg.Matrix.StorageModes {
		for _, pp := range cfg.Matrix.PackageParallel {
			for _, tp := range cfg.Matrix.TestParallel {
				cells = append(cells, cell{storage: s, pkgP: pp, testP: tp})
			}
		}
	}

	var schedule []RunSpec
	idx := 1

	// Warm-up runs are executed first per cell and tagged IsWarmup=true.
	for w := 0; w < cfg.Matrix.WarmupRuns; w++ {
		for _, c := range cells {
			schedule = append(schedule, RunSpec{
				Index:           idx,
				IsWarmup:        true,
				StorageMode:     c.storage,
				PackageParallel: c.pkgP,
				TestParallel:    c.testP,
			})
			idx++
		}
	}

	var measured []RunSpec
	order := cfg.Matrix.Order
	if order == "" {
		order = "alternate"
	}

	switch order {
	case "sequential":
		for _, c := range cells {
			for r := 0; r < cfg.Matrix.Repetitions; r++ {
				measured = append(measured, RunSpec{
					StorageMode:     c.storage,
					PackageParallel: c.pkgP,
					TestParallel:    c.testP,
				})
			}
		}
	case "alternate", "random":
		for r := 0; r < cfg.Matrix.Repetitions; r++ {
			for _, c := range cells {
				measured = append(measured, RunSpec{
					StorageMode:     c.storage,
					PackageParallel: c.pkgP,
					TestParallel:    c.testP,
				})
			}
		}
	}

	seed := cfg.Matrix.Seed
	if order == "random" {
		if seed == 0 {
			seed = time.Now().UnixNano()
		}
		rng := rand.New(rand.NewPCG(uint64(seed), uint64(seed)^0x9e3779b97f4a7c15))
		rng.Shuffle(len(measured), func(i, j int) {
			measured[i], measured[j] = measured[j], measured[i]
		})
	}

	for i := range measured {
		measured[i].Index = idx
		idx++
	}

	return append(schedule, measured...), seed, nil
}
