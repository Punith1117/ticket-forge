package artifacts

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ValidationResult summarizes artifact completeness, JSONL syntax, and checksum verification.
type ValidationResult struct {
	RunDir string   `json:"run_dir"`
	Valid  bool     `json:"valid"`
	Errors []string `json:"errors,omitempty"`
}

var requiredRunFiles = []string{
	"manifest.json",
	"config.json",
	"run.log",
	"stdout.log",
	"stderr.log",
	"checksums.txt",
}

// ValidateRunDir verifies required files, manifest JSON, JSONL files, and SHA-256 checksums.
func ValidateRunDir(runDir string) ValidationResult {
	res := ValidationResult{RunDir: runDir, Valid: true}

	for _, name := range requiredRunFiles {
		p := filepath.Join(runDir, name)
		if _, err := os.Stat(p); err != nil {
			res.Valid = false
			res.Errors = append(res.Errors, fmt.Sprintf("missing required artifact %s: %v", name, err))
		}
	}

	if data, err := os.ReadFile(filepath.Join(runDir, "manifest.json")); err == nil {
		var m RunManifest
		if uErr := json.Unmarshal(data, &m); uErr != nil {
			res.Valid = false
			res.Errors = append(res.Errors, fmt.Sprintf("invalid manifest.json: %v", uErr))
		} else if m.RunID == "" || m.SchemaVersion == "" {
			res.Valid = false
			res.Errors = append(res.Errors, "manifest.json missing run_id or schema_version")
		}
	}

	for _, jsonlName := range []string{"activity.jsonl", "checkpoints.jsonl", "resource-metrics.jsonl"} {
		p := filepath.Join(runDir, jsonlName)
		if _, err := os.Stat(p); err == nil {
			if vErr := ValidateJSONLFile(p); vErr != nil {
				res.Valid = false
				res.Errors = append(res.Errors, vErr.Error())
			}
		}
	}

	provDir := filepath.Join(runDir, "provisioning")
	if entries, err := os.ReadDir(provDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
				if vErr := ValidateJSONLFile(filepath.Join(provDir, e.Name())); vErr != nil {
					res.Valid = false
					res.Errors = append(res.Errors, vErr.Error())
				}
			}
		}
	}

	if cErr := verifyChecksums(runDir); cErr != nil {
		res.Valid = false
		res.Errors = append(res.Errors, cErr.Error())
	}

	return res
}

// ValidateJSONLFile checks that every non-empty line in path is valid JSON.
func ValidateJSONLFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("opening %s: %w", path, err)
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if !json.Valid([]byte(line)) {
			return fmt.Errorf("invalid JSON in %s at line %d", filepath.Base(path), lineNo)
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("scanning %s: %w", filepath.Base(path), err)
	}
	return nil
}

func verifyChecksums(runDir string) error {
	data, err := os.ReadFile(filepath.Join(runDir, "checksums.txt"))
	if err != nil {
		return fmt.Errorf("reading checksums.txt: %w", err)
	}
	for i, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "  ", 2)
		if len(parts) != 2 {
			return fmt.Errorf("malformed checksum line %d", i+1)
		}
		expected, rel := parts[0], parts[1]
		actual, err := sha256File(filepath.Join(runDir, filepath.FromSlash(rel)))
		if err != nil {
			return fmt.Errorf("checksum target %s: %w", rel, err)
		}
		if actual != expected {
			return fmt.Errorf("checksum mismatch for %s: got %s want %s", rel, actual, expected)
		}
	}
	return nil
}
