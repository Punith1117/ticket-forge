// Package preflight inspects the host, Git repository, Go toolchain, and container runtime
// before an experiment runs, failing early on missing prerequisites and sanitizing secrets.
package preflight

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Report captures environment metadata, runtime capabilities, and preflight diagnostics.
type Report struct {
	CapturedAt              string            `json:"captured_at"`
	GoVersion               string            `json:"go_version"`
	GitVersion              string            `json:"git_version,omitempty"`
	GitCommit               string            `json:"git_commit,omitempty"`
	GitTag                  string            `json:"git_tag,omitempty"`
	GitDirty                *bool             `json:"git_dirty"`
	GitDiffStat             string            `json:"git_diff_stat,omitempty"`
	ContainerRuntime        string            `json:"container_runtime,omitempty"`
	ContainerRuntimeVersion string            `json:"container_runtime_version,omitempty"`
	RuntimeEndpoint         string            `json:"runtime_endpoint,omitempty"`
	PodmanStorageDriver     string            `json:"podman_storage_driver,omitempty"`
	PodmanGraphRoot         string            `json:"podman_graph_root,omitempty"`
	BackingFilesystem       string            `json:"backing_filesystem,omitempty"`
	HostOS                  string            `json:"host_os"`
	HostArch                string            `json:"host_arch"`
	KernelVersion           string            `json:"kernel_version,omitempty"`
	CPUModel                string            `json:"cpu_model,omitempty"`
	PhysicalCores           *int              `json:"physical_cores"`
	LogicalCPUs             int               `json:"logical_cpus"`
	TotalRAMBytes           *uint64           `json:"total_ram_bytes"`
	AvailRAMBytes           *uint64           `json:"avail_ram_bytes"`
	EffectiveEnv            map[string]string `json:"effective_env"`
	Warnings                []string          `json:"warnings,omitempty"`
	Errors                  []string          `json:"errors,omitempty"`
}

var userRuntimePathRe = regexp.MustCompile(`/run/user/\d+/`)

// SanitizeEndpoint redacts numeric UIDs from user runtime socket paths.
func SanitizeEndpoint(endpoint string) string {
	return userRuntimePathRe.ReplaceAllString(endpoint, "/run/user/<UID>/")
}

// Check runs all preflight checks and gathers host/software/runtime metadata.
func Check(ctx context.Context, repoRoot string) Report {
	logical := runtime.NumCPU()
	rep := Report{
		CapturedAt:   time.Now().UTC().Format(time.RFC3339Nano),
		GoVersion:    runtime.Version(),
		HostOS:       runtime.GOOS,
		HostArch:     runtime.GOARCH,
		LogicalCPUs:  logical,
		EffectiveEnv: collectSafeEnv(),
	}

	if out, err := runCmd(ctx, repoRoot, "git", "--version"); err == nil {
		rep.GitVersion = strings.TrimSpace(out)
	} else {
		rep.Errors = append(rep.Errors, "git not available: "+err.Error())
	}

	if out, err := runCmd(ctx, repoRoot, "git", "rev-parse", "HEAD"); err == nil {
		rep.GitCommit = strings.TrimSpace(out)
	}
	if out, err := runCmd(ctx, repoRoot, "git", "describe", "--tags", "--exact-match", "HEAD"); err == nil {
		rep.GitTag = strings.TrimSpace(out)
	}
	if out, err := runCmd(ctx, repoRoot, "git", "status", "--porcelain"); err == nil {
		dirty := strings.TrimSpace(out) != ""
		rep.GitDirty = &dirty
		if dirty {
			if diffOut, dErr := runCmd(ctx, repoRoot, "git", "diff", "--stat"); dErr == nil {
				rep.GitDiffStat = strings.TrimSpace(diffOut)
			}
			rep.Warnings = append(rep.Warnings, "git working tree has uncommitted changes")
		}
	}

	detectContainerRuntime(ctx, &rep)
	detectHostMetadata(ctx, &rep)

	return rep
}

// AvailRAMNow reads current available RAM in bytes on Linux, or nil on unsupported OSes.
func AvailRAMNow() *uint64 {
	if runtime.GOOS != "linux" {
		return nil
	}
	_, avail := readLinuxMemInfo()
	return avail
}

func detectContainerRuntime(ctx context.Context, rep *Report) {
	provider := os.Getenv("TESTCONTAINERS_PROVIDER")
	dockerHost := os.Getenv("DOCKER_HOST")
	if dockerHost == "" && provider == "podman" {
		if xdg := os.Getenv("XDG_RUNTIME_DIR"); xdg != "" {
			candidate := filepath.Join(xdg, "podman", "podman.sock")
			if _, err := os.Stat(candidate); err == nil {
				dockerHost = "unix://" + candidate
			}
		}
	}
	if dockerHost != "" {
		rep.RuntimeEndpoint = SanitizeEndpoint(dockerHost)
	}

	switch {
	case provider == "podman" || strings.Contains(dockerHost, "podman"):
		rep.ContainerRuntime = "podman"
	case provider == "docker":
		rep.ContainerRuntime = "docker"
	default:
		if _, err := exec.LookPath("podman"); err == nil && strings.Contains(dockerHost, "podman") {
			rep.ContainerRuntime = "podman"
		} else if _, err := exec.LookPath("docker"); err == nil {
			rep.ContainerRuntime = "docker"
		} else if _, err := exec.LookPath("podman"); err == nil {
			rep.ContainerRuntime = "podman"
		}
	}

	if rep.ContainerRuntime == "" {
		rep.Errors = append(rep.Errors, "neither podman nor docker CLI found in PATH")
		return
	}

	if out, err := runCmd(ctx, "", rep.ContainerRuntime, "--version"); err == nil {
		rep.ContainerRuntimeVersion = strings.TrimSpace(out)
	} else {
		rep.Errors = append(rep.Errors, fmt.Sprintf("%s --version failed: %v", rep.ContainerRuntime, err))
	}

	if rep.ContainerRuntime == "podman" {
		if out, err := runCmd(ctx, "", "podman", "info", "--format", "{{.Store.GraphDriverName}}"); err == nil {
			rep.PodmanStorageDriver = strings.TrimSpace(out)
		} else {
			rep.Warnings = append(rep.Warnings, "podman info failed (is podman socket/service running?): "+err.Error())
		}
		if out, err := runCmd(ctx, "", "podman", "info", "--format", "{{.Store.GraphRoot}}"); err == nil {
			graphRoot := strings.TrimSpace(out)
			rep.PodmanGraphRoot = SanitizeHome(graphRoot)
			if runtime.GOOS == "linux" && graphRoot != "" {
				if fsOut, fsErr := runCmd(ctx, "", "stat", "-f", "-c", "%T", graphRoot); fsErr == nil {
					rep.BackingFilesystem = strings.TrimSpace(fsOut)
				}
			}
		}
	}
}

// SanitizeHome replaces the current user's home directory prefix with ~.
func SanitizeHome(path string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return path
	}
	if strings.HasPrefix(path, home) {
		return "~" + strings.TrimPrefix(path, home)
	}
	return path
}

func detectHostMetadata(ctx context.Context, rep *Report) {
	if runtime.GOOS == "linux" {
		if out, err := runCmd(ctx, "", "uname", "-r"); err == nil {
			rep.KernelVersion = strings.TrimSpace(out)
		}
		rep.CPUModel, rep.PhysicalCores = readLinuxCPUInfo()
		rep.TotalRAMBytes, rep.AvailRAMBytes = readLinuxMemInfo()
		return
	}
	if out, err := runCmd(ctx, "", "uname", "-r"); err == nil {
		rep.KernelVersion = strings.TrimSpace(out)
	}
}

func readLinuxCPUInfo() (string, *int) {
	data, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return "", nil
	}
	var model string
	coreSet := make(map[string]struct{})
	var physID, coreID string
	for _, line := range strings.Split(string(data), "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			if physID != "" && coreID != "" {
				coreSet[physID+":"+coreID] = struct{}{}
			}
			physID, coreID = "", ""
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		switch k {
		case "model name":
			if model == "" {
				model = v
			}
		case "physical id":
			physID = v
		case "core id":
			coreID = v
		}
	}
	if len(coreSet) > 0 {
		n := len(coreSet)
		return model, &n
	}
	return model, nil
}

func readLinuxMemInfo() (*uint64, *uint64) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return nil, nil
	}
	var total, avail *uint64
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		kb, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		b := kb * 1024
		switch fields[0] {
		case "MemTotal:":
			total = &b
		case "MemAvailable:":
			avail = &b
		}
	}
	return total, avail
}

func collectSafeEnv() map[string]string {
	allowPrefixes := []string{"TEST_", "TESTCONTAINERS_", "GO"}
	allowExact := map[string]bool{
		"DOCKER_HOST":        true,
		"POSTGRES_MAX_CONNS": true,
		"POSTGRES_MIN_CONNS": true,
	}
	out := make(map[string]string)
	for _, entry := range os.Environ() {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(k)
		if strings.Contains(upper, "PASSWORD") || strings.Contains(upper, "SECRET") || strings.Contains(upper, "TOKEN") || strings.Contains(upper, "KEY") {
			continue
		}
		allowed := allowExact[k]
		if !allowed {
			for _, p := range allowPrefixes {
				if strings.HasPrefix(k, p) {
					allowed = true
					break
				}
			}
		}
		if allowed {
			if k == "DOCKER_HOST" {
				v = SanitizeEndpoint(v)
			}
			out[k] = v
		}
	}
	return out
}

func runCmd(ctx context.Context, dir, name string, args ...string) (string, error) {
	cCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(cCtx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}
