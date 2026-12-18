package collector

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParsePostgresCheckpoints(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	pgLog := filepath.Join(dir, "postgres.log")
	outJSONL := filepath.Join(dir, "checkpoints.jsonl")

	logContent := `2026-12-18 17:00:01.123 UTC [28] LOG:  checkpoint starting: time
2026-12-18 17:00:02.456 UTC [28] LOG:  checkpoint complete: wrote 123 buffers (0.8%); 1 WAL file(s) added, 0 removed, 2 recycled; write=1.100 s, sync=0.200 s, total=1.333 s; sync files=12, longest=0.050 s, average=0.016 s; distance=1024 kB, estimate=1024 kB
`
	if err := os.WriteFile(pgLog, []byte(logContent), 0o644); err != nil {
		t.Fatalf("write pgLog: %v", err)
	}

	if err := ParsePostgresCheckpoints(pgLog, outJSONL); err != nil {
		t.Fatalf("ParsePostgresCheckpoints: %v", err)
	}

	data, err := os.ReadFile(outJSONL)
	if err != nil {
		t.Fatalf("read outJSONL: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected 1 checkpoint event, got %d", len(lines))
	}

	var ev CheckpointEvent
	if err := json.Unmarshal([]byte(lines[0]), &ev); err != nil {
		t.Fatalf("unmarshal checkpoint event: %v", err)
	}
	if ev.Reason != "time" {
		t.Fatalf("expected reason 'time', got %q", ev.Reason)
	}
	if ev.BuffersWritten == nil || *ev.BuffersWritten != 123 {
		t.Fatalf("expected buffers_written=123, got %v", ev.BuffersWritten)
	}
	if ev.SyncMS == nil || *ev.SyncMS != 200.0 {
		t.Fatalf("expected sync_ms=200, got %v", ev.SyncMS)
	}
	if ev.FilesRecycled == nil || *ev.FilesRecycled != 2 {
		t.Fatalf("expected files_recycled=2, got %v", ev.FilesRecycled)
	}
}
