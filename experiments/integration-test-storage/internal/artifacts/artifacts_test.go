package artifacts

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCreateRunDirNoOverwriteAndChecksums(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	runID, err := NewRunID()
	if err != nil {
		t.Fatalf("NewRunID: %v", err)
	}

	runDir, err := CreateRunDir(base, "exp-1", runID)
	if err != nil {
		t.Fatalf("CreateRunDir: %v", err)
	}

	if _, err := CreateRunDir(base, "exp-1", runID); err == nil {
		t.Fatal("expected CreateRunDir to fail when run directory already exists")
	}

	if err := WriteJSONAtomic(filepath.Join(runDir, "manifest.json"), RunManifest{
		SchemaVersion: SchemaVersion,
		RunID:         runID,
		ExperimentID:  "exp-1",
		StorageMode:   "tmpfs",
	}); err != nil {
		t.Fatalf("WriteJSONAtomic manifest: %v", err)
	}
	if err := WriteJSONAtomic(filepath.Join(runDir, "config.json"), map[string]string{"ok": "1"}); err != nil {
		t.Fatalf("WriteJSONAtomic config: %v", err)
	}
	for _, f := range []string{"run.log", "stdout.log", "stderr.log"} {
		if err := os.WriteFile(filepath.Join(runDir, f), []byte("log\n"), 0o644); err != nil {
			t.Fatalf("write %s: %v", f, err)
		}
	}
	if err := os.WriteFile(filepath.Join(runDir, "activity.jsonl"), []byte("{\"a\":1}\n"), 0o644); err != nil {
		t.Fatalf("write activity.jsonl: %v", err)
	}

	if err := WriteChecksums(runDir); err != nil {
		t.Fatalf("WriteChecksums: %v", err)
	}

	res := ValidateRunDir(runDir)
	if !res.Valid {
		t.Fatalf("expected valid run dir, got errors: %v", res.Errors)
	}

	// Tamper with a file and ensure checksum validation catches it.
	if err := os.WriteFile(filepath.Join(runDir, "stdout.log"), []byte("tampered\n"), 0o644); err != nil {
		t.Fatalf("tamper stdout.log: %v", err)
	}
	res2 := ValidateRunDir(runDir)
	if res2.Valid {
		t.Fatal("expected ValidateRunDir to fail after file modification")
	}
}
