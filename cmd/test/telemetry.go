package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Punith1117/ticket-forge/internal/database"
	"github.com/jackc/pgx/v5"
	"github.com/testcontainers/testcontainers-go"
)

const (
	telemetrySchemaVersion = "1.0"
	activitySampleInterval = 250 * time.Millisecond
)

type runnerPhases struct {
	SchemaVersion      string                `json:"schema_version"`
	RunID              string                `json:"run_id,omitempty"`
	StorageMode        string                `json:"storage_mode"`
	PostgresImage      string                `json:"postgres_image"`
	PostgresDigest     string                `json:"postgres_digest,omitempty"`
	ContainerID        string                `json:"container_id,omitempty"`
	ContainerStartMS   *float64              `json:"container_start_ms"`
	TemplateCreateMS   *float64              `json:"template_create_ms"`
	MigrationMS        *float64              `json:"migration_ms"`
	GoTestMS           *float64              `json:"go_test_ms"`
	ExitCode           *int                  `json:"exit_code"`
	Cancelled          bool                  `json:"cancelled"`
	CheckpointerBefore *checkpointerSnapshot `json:"checkpointer_before,omitempty"`
	CheckpointerAfter  *checkpointerSnapshot `json:"checkpointer_after,omitempty"`
	CollectorErrors    []string              `json:"collector_errors,omitempty"`
}

type checkpointerSnapshot struct {
	CapturedAt     string  `json:"captured_at"`
	NumTimed       int64   `json:"num_timed"`
	NumRequested   int64   `json:"num_requested"`
	NumDone        int64   `json:"num_done"`
	WriteTimeMS    float64 `json:"write_time_ms"`
	SyncTimeMS     float64 `json:"sync_time_ms"`
	BuffersWritten int64   `json:"buffers_written"`
	SLRUWritten    int64   `json:"slru_written"`
}

type activitySample struct {
	Timestamp          string           `json:"timestamp"`
	ElapsedMS          int64            `json:"elapsed_ms"`
	SamplingIntervalMS int64            `json:"sampling_interval_ms"`
	TotalConns         *int             `json:"total_conns"`
	Active             *int             `json:"active"`
	Idle               *int             `json:"idle"`
	Starting           *int             `json:"starting"`
	Waiting            *int             `json:"waiting"`
	ClonesActive       *int             `json:"clones_active"`
	DropsActive        *int             `json:"drops_active"`
	WaitGroups         []waitEventGroup `json:"wait_groups,omitempty"`
	SamplerError       string           `json:"sampler_error,omitempty"`
}

type waitEventGroup struct {
	State         string `json:"state"`
	WaitEventType string `json:"wait_event_type"`
	WaitEvent     string `json:"wait_event"`
	Count         int    `json:"count"`
}

func msPtr(d time.Duration) *float64 {
	v := float64(d) / float64(time.Millisecond)
	return &v
}

func intPtr(v int) *int {
	return &v
}

func snapshotCheckpointer(ctx context.Context, adminCfg database.Config) (*checkpointerSnapshot, error) {
	qCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	conn, err := pgx.Connect(qCtx, adminCfg.ConnectionString())
	if err != nil {
		return nil, err
	}
	defer conn.Close(qCtx)

	var snap checkpointerSnapshot
	snap.CapturedAt = time.Now().UTC().Format(time.RFC3339Nano)
	err = conn.QueryRow(qCtx, `
		SELECT
			num_timed,
			num_requested,
			num_done,
			write_time,
			sync_time,
			buffers_written,
			slru_written
		FROM pg_stat_checkpointer
	`).Scan(
		&snap.NumTimed,
		&snap.NumRequested,
		&snap.NumDone,
		&snap.WriteTimeMS,
		&snap.SyncTimeMS,
		&snap.BuffersWritten,
		&snap.SLRUWritten,
	)
	if err != nil {
		return nil, err
	}
	return &snap, nil
}

func startActivitySampler(parentCtx context.Context, adminCfg database.Config, telemetryDir string) (func(), error) {
	if err := os.MkdirAll(telemetryDir, 0o755); err != nil {
		return nil, fmt.Errorf("creating telemetry dir: %w", err)
	}

	outPath := filepath.Join(telemetryDir, "activity.jsonl")
	f, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, fmt.Errorf("creating activity.jsonl: %w", err)
	}

	samplerCtx, cancel := context.WithCancel(parentCtx)
	var wg sync.WaitGroup
	wg.Add(1)

	go func() {
		defer wg.Done()
		defer f.Close()

		writeSample := func(s activitySample) {
			b, mErr := json.Marshal(s)
			if mErr != nil {
				return
			}
			b = append(b, '\n')
			_, _ = f.Write(b)
		}

		connCtx, connCancel := context.WithTimeout(samplerCtx, 3*time.Second)
		conn, err := pgx.Connect(connCtx, adminCfg.ConnectionString())
		connCancel()
		if err != nil {
			writeSample(activitySample{
				Timestamp:          time.Now().UTC().Format(time.RFC3339Nano),
				SamplingIntervalMS: int64(activitySampleInterval / time.Millisecond),
				SamplerError:       fmt.Sprintf("connect: %v", err),
			})
			return
		}
		defer func() {
			closeCtx, closeCancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = conn.Close(closeCtx)
			closeCancel()
		}()

		ticker := time.NewTicker(activitySampleInterval)
		defer ticker.Stop()

		startedAt := time.Now()
		for {
			select {
			case <-samplerCtx.Done():
				return
			case <-ticker.C:
				sample := queryActivitySample(samplerCtx, conn, time.Since(startedAt))
				writeSample(sample)
			}
		}
	}()

	return func() {
		cancel()
		wg.Wait()
	}, nil
}

func queryActivitySample(parentCtx context.Context, conn *pgx.Conn, elapsed time.Duration) activitySample {
	sample := activitySample{
		Timestamp:          time.Now().UTC().Format(time.RFC3339Nano),
		ElapsedMS:          elapsed.Milliseconds(),
		SamplingIntervalMS: int64(activitySampleInterval / time.Millisecond),
	}

	qCtx, cancel := context.WithTimeout(parentCtx, 200*time.Millisecond)
	defer cancel()

	var total, active, idle, starting, waiting, clones, drops int
	err := conn.QueryRow(qCtx, `
		SELECT
			count(*) AS total,
			count(*) FILTER (WHERE state = 'active') AS active,
			count(*) FILTER (WHERE state = 'idle') AS idle,
			count(*) FILTER (WHERE state = 'starting') AS starting,
			count(*) FILTER (WHERE state = 'active' AND wait_event_type IS NOT NULL) AS waiting,
			count(*) FILTER (WHERE state = 'active' AND query ILIKE 'CREATE DATABASE%') AS clones,
			count(*) FILTER (WHERE state = 'active' AND query ILIKE 'DROP DATABASE%') AS drops
		FROM pg_stat_activity
		WHERE pid <> pg_backend_pid()
	`).Scan(&total, &active, &idle, &starting, &waiting, &clones, &drops)
	if err != nil {
		sample.SamplerError = err.Error()
		return sample
	}

	sample.TotalConns = &total
	sample.Active = &active
	sample.Idle = &idle
	sample.Starting = &starting
	sample.Waiting = &waiting
	sample.ClonesActive = &clones
	sample.DropsActive = &drops

	rows, err := conn.Query(qCtx, `
		SELECT
			coalesce(state, 'bg'),
			coalesce(wait_event_type, '-'),
			coalesce(wait_event, '-'),
			count(*)
		FROM pg_stat_activity
		WHERE pid <> pg_backend_pid()
		  AND (state = 'active' OR wait_event_type IS NOT NULL)
		GROUP BY 1, 2, 3
		ORDER BY 4 DESC
	`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var g waitEventGroup
			if scanErr := rows.Scan(&g.State, &g.WaitEventType, &g.WaitEvent, &g.Count); scanErr == nil {
				sample.WaitGroups = append(sample.WaitGroups, g)
			}
		}
	}

	return sample
}

func collectContainerArtifacts(ctr testcontainers.Container, telemetryDir string) (string, []string) {
	if ctr == nil || telemetryDir == "" {
		return "", nil
	}

	var errs []string
	if err := os.MkdirAll(telemetryDir, 0o755); err != nil {
		return "", []string{fmt.Sprintf("mkdir telemetry dir: %v", err)}
	}

	// Collect PostgreSQL container logs using a fresh background context.
	logCtx, logCancel := context.WithTimeout(context.Background(), 10*time.Second)
	rc, err := ctr.Logs(logCtx)
	if err != nil {
		errs = append(errs, fmt.Sprintf("container logs: %v", err))
	} else {
		logPath := filepath.Join(telemetryDir, "postgres.log")
		if f, fErr := os.Create(logPath); fErr != nil {
			errs = append(errs, fmt.Sprintf("create postgres.log: %v", fErr))
		} else {
			if _, cpErr := io.Copy(f, rc); cpErr != nil {
				errs = append(errs, fmt.Sprintf("write postgres.log: %v", cpErr))
			}
			_ = f.Close()
		}
		_ = rc.Close()
	}
	logCancel()

	// Collect sanitized container inspect output.
	var digest string
	inspectCtx, inspectCancel := context.WithTimeout(context.Background(), 5*time.Second)
	inspectData, err := ctr.Inspect(inspectCtx)
	inspectCancel()
	if err != nil {
		errs = append(errs, fmt.Sprintf("container inspect: %v", err))
	} else if inspectData != nil {
		digest = inspectData.Image
		if inspectData.Config != nil && len(inspectData.Config.Env) > 0 {
			scrubbed := make([]string, 0, len(inspectData.Config.Env))
			for _, entry := range inspectData.Config.Env {
				k, _, ok := strings.Cut(entry, "=")
				if !ok {
					continue
				}
				upper := strings.ToUpper(k)
				if strings.Contains(upper, "PASSWORD") || strings.Contains(upper, "SECRET") || strings.Contains(upper, "TOKEN") || strings.Contains(upper, "KEY") {
					scrubbed = append(scrubbed, k+"=[REDACTED]")
				} else {
					scrubbed = append(scrubbed, entry)
				}
			}
			inspectData.Config.Env = scrubbed
		}

		b, mErr := json.MarshalIndent(inspectData, "", "  ")
		if mErr != nil {
			errs = append(errs, fmt.Sprintf("marshal container inspect: %v", mErr))
		} else if wErr := os.WriteFile(filepath.Join(telemetryDir, "container-inspect.json"), b, 0o644); wErr != nil {
			errs = append(errs, fmt.Sprintf("write container-inspect.json: %v", wErr))
		}
	}

	return digest, errs
}

func writeRunnerPhases(telemetryDir string, phases runnerPhases) error {
	if telemetryDir == "" {
		return nil
	}
	if err := os.MkdirAll(telemetryDir, 0o755); err != nil {
		return err
	}
	phases.SchemaVersion = telemetrySchemaVersion

	b, err := json.MarshalIndent(phases, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')

	target := filepath.Join(telemetryDir, "runner-phases.json")
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}
