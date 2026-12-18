// Package collector parses PostgreSQL checkpoint logs and samples host/container resources.
package collector

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// CheckpointEvent represents a single PostgreSQL checkpoint parsed from postgres.log.
type CheckpointEvent struct {
	StartedAt      string   `json:"started_at,omitempty"`
	CompletedAt    string   `json:"completed_at"`
	Reason         string   `json:"reason,omitempty"`
	BuffersWritten *int64   `json:"buffers_written"`
	FilesAdded     *int64   `json:"files_added"`
	FilesRemoved   *int64   `json:"files_removed"`
	FilesRecycled  *int64   `json:"files_recycled"`
	WriteMS        *float64 `json:"write_ms"`
	SyncMS         *float64 `json:"sync_ms"`
	TotalMS        *float64 `json:"total_ms"`
	SyncFiles      *int64   `json:"sync_files"`
	LongestSyncMS  *float64 `json:"longest_sync_ms"`
	AverageSyncMS  *float64 `json:"average_sync_ms"`
	RawLine        string   `json:"raw_line"`
}

var (
	pgTimestampRe = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}(?:\.\d+)? \w+)`)
	cpStartRe     = regexp.MustCompile(`checkpoint starting:\s*(.+)$`)
	cpCompleteRe  = regexp.MustCompile(`checkpoint complete:\s*(.+)$`)
	wroteBufRe    = regexp.MustCompile(`wrote (\d+) buffers`)
	walFilesRe    = regexp.MustCompile(`(\d+) WAL file\(s\) added, (\d+) removed, (\d+) recycled`)
	writeSecRe    = regexp.MustCompile(`write=([0-9.]+) s`)
	syncSecRe     = regexp.MustCompile(`sync=([0-9.]+) s`)
	totalSecRe    = regexp.MustCompile(`total=([0-9.]+) s`)
	syncFilesRe   = regexp.MustCompile(`sync files=(\d+)`)
	longestSecRe  = regexp.MustCompile(`longest=([0-9.]+) s`)
	averageSecRe  = regexp.MustCompile(`average=([0-9.]+) s`)
)

// ParsePostgresCheckpoints extracts checkpoint events from pgLogPath and writes them as JSONL.
func ParsePostgresCheckpoints(pgLogPath, outJSONLPath string) error {
	in, err := os.Open(pgLogPath)
	if err != nil {
		return fmt.Errorf("opening postgres.log: %w", err)
	}
	defer in.Close()

	out, err := os.OpenFile(outJSONLPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("creating checkpoints.jsonl: %w", err)
	}
	defer out.Close()

	var pendingStartTS, pendingReason string
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	for scanner.Scan() {
		line := scanner.Text()
		ts := ""
		if m := pgTimestampRe.FindStringSubmatch(line); len(m) == 2 {
			ts = m[1]
		}

		if m := cpStartRe.FindStringSubmatch(line); len(m) == 2 {
			pendingStartTS = ts
			pendingReason = strings.TrimSpace(m[1])
			continue
		}

		if cpCompleteRe.MatchString(line) {
			ev := CheckpointEvent{
				StartedAt:      pendingStartTS,
				CompletedAt:    ts,
				Reason:         pendingReason,
				BuffersWritten: extractInt64(wroteBufRe, line, 1),
				WriteMS:        extractSecToMS(writeSecRe, line),
				SyncMS:         extractSecToMS(syncSecRe, line),
				TotalMS:        extractSecToMS(totalSecRe, line),
				SyncFiles:      extractInt64(syncFilesRe, line, 1),
				LongestSyncMS:  extractSecToMS(longestSecRe, line),
				AverageSyncMS:  extractSecToMS(averageSecRe, line),
				RawLine:        line,
			}
			if wm := walFilesRe.FindStringSubmatch(line); len(wm) == 4 {
				ev.FilesAdded = parseInt64Ptr(wm[1])
				ev.FilesRemoved = parseInt64Ptr(wm[2])
				ev.FilesRecycled = parseInt64Ptr(wm[3])
			}

			b, mErr := json.Marshal(ev)
			if mErr == nil {
				_, _ = out.Write(append(b, '\n'))
			}
			pendingStartTS = ""
			pendingReason = ""
		}
	}

	return scanner.Err()
}

func extractInt64(re *regexp.Regexp, line string, group int) *int64 {
	m := re.FindStringSubmatch(line)
	if len(m) <= group {
		return nil
	}
	return parseInt64Ptr(m[group])
}

func parseInt64Ptr(s string) *int64 {
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return nil
	}
	return &v
}

func extractSecToMS(re *regexp.Regexp, line string) *float64 {
	m := re.FindStringSubmatch(line)
	if len(m) < 2 {
		return nil
	}
	sec, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return nil
	}
	ms := sec * 1000.0
	return &ms
}
