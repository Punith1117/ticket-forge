package config

import "testing"

func TestValidateAndBuildSchedule(t *testing.T) {
	t.Parallel()

	cfg := ExperimentConfig{
		ExperimentID:  "test-exp",
		SchemaVersion: SchemaVersion,
		Controlled:    DefaultControlled(),
		Matrix: MatrixConfig{
			StorageModes:    []string{"storage", "tmpfs"},
			PackageParallel: []int{2},
			TestParallel:    []int{4},
			WarmupRuns:      1,
			Repetitions:     3,
			Order:           "random",
			Seed:            42,
		},
	}

	sched, seed, err := BuildSchedule(cfg)
	if err != nil {
		t.Fatalf("BuildSchedule failed: %v", err)
	}
	if seed != 42 {
		t.Fatalf("expected seed 42, got %d", seed)
	}
	// 1 warmup * 2 cells + 3 reps * 2 cells = 8
	if len(sched) != 8 {
		t.Fatalf("expected 8 scheduled runs, got %d", len(sched))
	}
	if !sched[0].IsWarmup || !sched[1].IsWarmup {
		t.Fatal("expected first 2 runs to be warmups")
	}
	for i := 2; i < len(sched); i++ {
		if sched[i].IsWarmup {
			t.Fatalf("did not expect warmup at index %d", i)
		}
	}
}

func TestValidateRejectsInvalidStorage(t *testing.T) {
	t.Parallel()

	cfg := ExperimentConfig{
		ExperimentID: "bad",
		Matrix: MatrixConfig{
			StorageModes:    []string{"nvme"},
			PackageParallel: []int{1},
			TestParallel:    []int{1},
			Repetitions:     1,
		},
	}
	if err := Validate(cfg); err == nil {
		t.Fatal("expected error for invalid storage mode")
	}
}
