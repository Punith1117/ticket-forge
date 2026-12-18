package testdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const telemetrySchemaVersion = "1.0"

var telemetryWriteMu sync.Mutex

type provisioningEvent struct {
	SchemaVersion         string   `json:"schema_version"`
	RunID                 string   `json:"run_id,omitempty"`
	EventType             string   `json:"event_type"`
	PID                   int      `json:"pid"`
	TestName              string   `json:"test_name"`
	DBName                string   `json:"db_name"`
	Timestamp             string   `json:"timestamp"`
	CloneConnectMS        *float64 `json:"clone_connect_ms"`
	CloneExecMS           *float64 `json:"clone_exec_ms"`
	CloneAttempts         *int     `json:"clone_attempts"`
	Retries55006          *int     `json:"retries_55006"`
	RemainingBeforePoolMS *float64 `json:"remaining_before_pool_ms"`
	PoolCreatePingMS      *float64 `json:"pool_create_ping_ms"`
	TotalProvisionMS      *float64 `json:"total_provision_ms"`
	TeardownMS            *float64 `json:"teardown_ms"`
	Success               bool     `json:"success"`
	ErrorCategory         string   `json:"error_category,omitempty"`
	ErrorMessage          string   `json:"error_message,omitempty"`
}

type provisionMetrics struct {
	cloneConnectDur     time.Duration
	cloneExecDur        time.Duration
	cloneAttempts       int
	retries55006        int
	remainingBeforePool time.Duration
	poolDur             time.Duration
}

func telemetryDir() string {
	return os.Getenv("TESTDB_TELEMETRY_DIR")
}

func emitTelemetryEvent(ev provisioningEvent) {
	dir := telemetryDir()
	if dir == "" {
		return
	}

	ev.SchemaVersion = telemetrySchemaVersion
	ev.RunID = os.Getenv("TESTDB_RUN_ID")
	ev.PID = os.Getpid()
	ev.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)

	line, err := json.Marshal(ev)
	if err != nil {
		return
	}
	line = append(line, '\n')

	provDir := filepath.Join(dir, "provisioning")
	filePath := filepath.Join(provDir, fmt.Sprintf("%d.jsonl", ev.PID))

	telemetryWriteMu.Lock()
	defer telemetryWriteMu.Unlock()

	if err := os.MkdirAll(provDir, 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(filePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()

	_, _ = f.Write(line)
}

func recordTeardownEvent(testName, dbName string, dur time.Duration, err error) {
	ev := provisioningEvent{
		EventType:  "teardown",
		TestName:   testName,
		DBName:     dbName,
		TeardownMS: msPtr(dur),
		Success:    err == nil,
	}
	if err != nil {
		ev.ErrorCategory = categorizeError("teardown", err)
		ev.ErrorMessage = err.Error()
	}
	emitTelemetryEvent(ev)
}

func categorizeError(phase string, err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return phase + "_timeout"
	}
	if isObjectInUseError(err) {
		return "clone_55006"
	}
	return phase + "_error"
}

func msPtr(d time.Duration) *float64 {
	v := float64(d) / float64(time.Millisecond)
	return &v
}

func intPtr(v int) *int {
	return &v
}
