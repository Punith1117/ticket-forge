package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const resourceSampleInterval = 1 * time.Second

// ResourceSample records a 1-second host and container resource snapshot.
type ResourceSample struct {
	Timestamp         string   `json:"timestamp"`
	ElapsedMS         int64    `json:"elapsed_ms"`
	HostMemAvailBytes *uint64  `json:"host_mem_avail_bytes"`
	HostSwapUsedBytes *uint64  `json:"host_swap_used_bytes"`
	ContainerCPUPct   *float64 `json:"container_cpu_pct"`
	ContainerMemBytes *uint64  `json:"container_mem_bytes"`
	ContainerMemLimit *uint64  `json:"container_mem_limit_bytes"`
	RuntimeStatsError string   `json:"runtime_stats_error,omitempty"`
}

// StartResourceSampler launches a 1s background sampler writing resource-metrics.jsonl.
// Calling the returned stop function halts sampling and returns peak container memory bytes (if observed).
func StartResourceSampler(parentCtx context.Context, runtimeName, outJSONLPath string) (func() *uint64, error) {
	f, err := os.OpenFile(outJSONLPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, err
	}

	sCtx, cancel := context.WithCancel(parentCtx)
	var wg sync.WaitGroup
	var peakMu sync.Mutex
	var peakMem *uint64

	wg.Add(1)
	go func() {
		defer wg.Done()
		defer f.Close()

		ticker := time.NewTicker(resourceSampleInterval)
		defer ticker.Stop()

		started := time.Now()
		for {
			select {
			case <-sCtx.Done():
				return
			case <-ticker.C:
				sample := collectResourceSample(sCtx, runtimeName, time.Since(started))
				if sample.ContainerMemBytes != nil {
					peakMu.Lock()
					if peakMem == nil || *sample.ContainerMemBytes > *peakMem {
						v := *sample.ContainerMemBytes
						peakMem = &v
					}
					peakMu.Unlock()
				}
				if b, mErr := json.Marshal(sample); mErr == nil {
					_, _ = f.Write(append(b, '\n'))
				}
			}
		}
	}()

	return func() *uint64 {
		cancel()
		wg.Wait()
		peakMu.Lock()
		defer peakMu.Unlock()
		return peakMem
	}, nil
}

func collectResourceSample(ctx context.Context, runtimeName string, elapsed time.Duration) ResourceSample {
	s := ResourceSample{
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		ElapsedMS: elapsed.Milliseconds(),
	}

	if runtime.GOOS == "linux" {
		s.HostMemAvailBytes, s.HostSwapUsedBytes = readLinuxMemAndSwap()
	}

	if runtimeName == "podman" || runtimeName == "docker" {
		cpu, mem, limit, errMsg := queryContainerStats(ctx, runtimeName)
		s.ContainerCPUPct = cpu
		s.ContainerMemBytes = mem
		s.ContainerMemLimit = limit
		s.RuntimeStatsError = errMsg
	}

	return s
}

func readLinuxMemAndSwap() (*uint64, *uint64) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return nil, nil
	}
	var avail, swapTotal, swapFree *uint64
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
		case "MemAvailable:":
			avail = &b
		case "SwapTotal:":
			swapTotal = &b
		case "SwapFree:":
			swapFree = &b
		}
	}
	var swapUsed *uint64
	if swapTotal != nil && swapFree != nil && *swapTotal >= *swapFree {
		u := *swapTotal - *swapFree
		swapUsed = &u
	}
	return avail, swapUsed
}

func queryContainerStats(ctx context.Context, runtimeName string) (*float64, *uint64, *uint64, string) {
	qCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()

	cmd := exec.CommandContext(qCtx, runtimeName, "stats", "--no-stream", "--format", "json")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, nil, nil, strings.TrimSpace(stderr.String())
	}

	raw := strings.TrimSpace(stdout.String())
	if raw == "" {
		return nil, nil, nil, ""
	}

	type statEntry struct {
		CPUPerc  string `json:"CPUPerc"`
		CPU      string `json:"cpu_percent"`
		MemUsage string `json:"MemUsage"`
		MemRaw   string `json:"mem_usage"`
	}

	var entries []statEntry
	if strings.HasPrefix(raw, "[") {
		if err := json.Unmarshal([]byte(raw), &entries); err != nil {
			return nil, nil, nil, err.Error()
		}
	} else {
		for _, line := range strings.Split(raw, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			var e statEntry
			if err := json.Unmarshal([]byte(line), &e); err == nil {
				entries = append(entries, e)
			}
		}
	}

	if len(entries) == 0 {
		return nil, nil, nil, ""
	}

	e := entries[0]
	cpuStr := e.CPUPerc
	if cpuStr == "" {
		cpuStr = e.CPU
	}
	cpuStr = strings.TrimSuffix(strings.TrimSpace(cpuStr), "%")
	var cpuPtr *float64
	if v, err := strconv.ParseFloat(cpuStr, 64); err == nil {
		cpuPtr = &v
	}

	memStr := e.MemUsage
	if memStr == "" {
		memStr = e.MemRaw
	}
	memPtr, limitPtr := parseMemUsagePair(memStr)
	return cpuPtr, memPtr, limitPtr, ""
}

func parseMemUsagePair(s string) (*uint64, *uint64) {
	parts := strings.Split(s, "/")
	if len(parts) != 2 {
		return parseHumanBytes(s), nil
	}
	return parseHumanBytes(parts[0]), parseHumanBytes(parts[1])
}

func parseHumanBytes(s string) *uint64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	units := []struct {
		suffix string
		mult   float64
	}{
		{"GiB", 1024 * 1024 * 1024},
		{"MiB", 1024 * 1024},
		{"KiB", 1024},
		{"GB", 1000 * 1000 * 1000},
		{"MB", 1000 * 1000},
		{"kB", 1000},
		{"KB", 1000},
		{"B", 1},
	}
	for _, u := range units {
		if strings.HasSuffix(s, u.suffix) {
			numStr := strings.TrimSpace(strings.TrimSuffix(s, u.suffix))
			if v, err := strconv.ParseFloat(numStr, 64); err == nil {
				b := uint64(v * u.mult)
				return &b
			}
		}
	}
	return nil
}
