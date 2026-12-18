// Package artifacts manages immutable raw artifact directories, atomic manifest writes,
// SHA-256 checksums, and raw artifact validation.
package artifacts

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const SchemaVersion = "1.0"

// RunManifest records complete run-level provenance, configuration, timings, and counts.
// Pointer fields distinguish missing/unmeasured values (null) from 0.
type RunManifest struct {
	SchemaVersion           string         `json:"schema_version"`
	RunID                   string         `json:"run_id"`
	ExperimentID            string         `json:"experiment_id"`
	IsWarmup                bool           `json:"is_warmup"`
	StorageMode             string         `json:"storage_mode"`
	GitCommit               string         `json:"git_commit,omitempty"`
	GitTag                  string         `json:"git_tag,omitempty"`
	GitDirty                *bool          `json:"git_dirty"`
	GoVersion               string         `json:"go_version"`
	PostgresImage           string         `json:"postgres_image"`
	PostgresDigest          string         `json:"postgres_digest,omitempty"`
	ContainerRuntime        string         `json:"container_runtime,omitempty"`
	ContainerRuntimeVersion string         `json:"container_runtime_version,omitempty"`
	PodmanStorageDriver     string         `json:"podman_storage_driver,omitempty"`
	PodmanGraphRoot         string         `json:"podman_graph_root,omitempty"`
	HostOS                  string         `json:"host_os"`
	KernelVersion           string         `json:"kernel_version,omitempty"`
	CPUModel                string         `json:"cpu_model,omitempty"`
	PhysicalCores           *int           `json:"physical_cores"`
	LogicalCPUs             int            `json:"logical_cpus"`
	TotalRAMBytes           *uint64        `json:"total_ram_bytes"`
	AvailRAMBeforeBytes     *uint64        `json:"avail_ram_before_bytes"`
	PackageParallel         int            `json:"package_parallel"`
	TestParallel            int            `json:"test_parallel"`
	EffectiveTimeouts       map[string]int `json:"effective_timeouts"`
	EffectivePool           map[string]int `json:"effective_pool"`
	StartedAt               string         `json:"started_at"`
	EndedAt                 string         `json:"ended_at"`
	WallClockMS             float64        `json:"wall_clock_ms"`
	ContainerStartMS        *float64       `json:"container_start_ms"`
	TemplateCreateMS        *float64       `json:"template_create_ms"`
	MigrationMS             *float64       `json:"migration_ms"`
	GoTestMS                *float64       `json:"go_test_ms"`
	ExitCode                *int           `json:"exit_code"`
	Cancelled               bool           `json:"cancelled"`
	ProvisioningTotal       *int           `json:"provisioning_total"`
	ProvisioningOK          *int           `json:"provisioning_ok"`
	ProvisioningFail        *int           `json:"provisioning_fail"`
	PoolPingFail            *int           `json:"pool_ping_fail"`
	TeardownFail            *int           `json:"teardown_fail"`
	PeakContainerMemBytes   *uint64        `json:"peak_container_mem_bytes"`
	CollectorErrors         []string       `json:"collector_errors,omitempty"`
	MissingArtifacts        []string       `json:"missing_artifacts,omitempty"`
}

// NewRunID generates a collision-resistant UTC timestamped run identifier.
func NewRunID() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generating random run suffix: %w", err)
	}
	return fmt.Sprintf("%s-%s", time.Now().UTC().Format("20060102T150405Z"), hex.EncodeToString(b[:])), nil
}

// CreateRunDir creates an isolated, non-existing directory for a single run.
// It fails if the directory already exists so earlier artifacts are never overwritten.
func CreateRunDir(baseRawDir, experimentID, runID string) (string, error) {
	expDir := filepath.Join(baseRawDir, experimentID)
	if err := os.MkdirAll(expDir, 0o755); err != nil {
		return "", fmt.Errorf("creating experiment dir %q: %w", expDir, err)
	}

	runDir := filepath.Join(expDir, runID)
	if err := os.Mkdir(runDir, 0o755); err != nil {
		return "", fmt.Errorf("creating isolated run dir %q: %w", runDir, err)
	}
	return runDir, nil
}

// WriteJSONAtomic serializes v as indented JSON and writes it atomically via temp file + fsync + rename.
func WriteJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling %s: %w", filepath.Base(path), err)
	}
	data = append(data, '\n')

	tmpPath := path + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("creating temp file %s: %w", tmpPath, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("writing temp file %s: %w", tmpPath, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("syncing temp file %s: %w", tmpPath, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("closing temp file %s: %w", tmpPath, err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("renaming %s to %s: %w", tmpPath, path, err)
	}
	return nil
}

// WriteChecksums computes SHA-256 digests for all files in runDir (excluding checksums.txt)
// and writes checksums.txt atomically.
func WriteChecksums(runDir string) error {
	var relPaths []string
	err := filepath.WalkDir(runDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(runDir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "checksums.txt" || strings.HasSuffix(rel, ".tmp") {
			return nil
		}
		relPaths = append(relPaths, rel)
		return nil
	})
	if err != nil {
		return fmt.Errorf("walking run dir for checksums: %w", err)
	}

	sort.Strings(relPaths)

	var b strings.Builder
	for _, rel := range relPaths {
		sum, err := sha256File(filepath.Join(runDir, filepath.FromSlash(rel)))
		if err != nil {
			return fmt.Errorf("hashing %s: %w", rel, err)
		}
		fmt.Fprintf(&b, "%s  %s\n", sum, rel)
	}

	target := filepath.Join(runDir, "checksums.txt")
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
