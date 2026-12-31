package diagnostics

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestEnabledFromEnv(t *testing.T) {
	cases := []struct {
		name string
		val  string
		want bool
	}{
		{name: "unset defaults to false", val: "", want: false},
		{name: "false", val: "false", want: false},
		{name: "1 is not true", val: "1", want: false},
		{name: "uppercase TRUE is not true", val: "TRUE", want: false},
		{name: "true", val: "true", want: true},
		{name: "trimmed true", val: " true ", want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PPROF_ENABLED", tc.val)
			if got := EnabledFromEnv(); got != tc.want {
				t.Fatalf("EnabledFromEnv() with PPROF_ENABLED=%q = %v, want %v", tc.val, got, tc.want)
			}
		})
	}
}

func TestAddrFromEnv(t *testing.T) {
	t.Run("uses fallback when unset", func(t *testing.T) {
		t.Setenv("PPROF_ADDR", "")
		if got := AddrFromEnv(DefaultAPIAddr); got != DefaultAPIAddr {
			t.Fatalf("expected %q, got %q", DefaultAPIAddr, got)
		}
	})

	t.Run("uses fallback when whitespace only", func(t *testing.T) {
		t.Setenv("PPROF_ADDR", "   ")
		if got := AddrFromEnv(DefaultWorkerAddr); got != DefaultWorkerAddr {
			t.Fatalf("expected %q, got %q", DefaultWorkerAddr, got)
		}
	})

	t.Run("uses env override trimmed", func(t *testing.T) {
		t.Setenv("PPROF_ADDR", " 127.0.0.1:7070 ")
		if got := AddrFromEnv(DefaultAPIAddr); got != "127.0.0.1:7070" {
			t.Fatalf("expected %q, got %q", "127.0.0.1:7070", got)
		}
	})
}

func TestNewPprofMux(t *testing.T) {
	mux := NewPprofMux()

	okPaths := []string{
		"/debug/pprof/",
		"/debug/pprof/heap",
		"/debug/pprof/allocs",
		"/debug/pprof/goroutine",
		"/debug/pprof/mutex",
		"/debug/pprof/block",
		"/debug/pprof/cmdline",
	}
	for _, path := range okPaths {
		t.Run("allows "+path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s returned status %d, want %d", path, rec.Code, http.StatusOK)
			}
		})
	}

	notFoundPaths := []string{
		"/healthz",
		"/debug/other",
	}
	for _, path := range notFoundPaths {
		t.Run("rejects "+path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("GET %s returned status %d, want %d", path, rec.Code, http.StatusNotFound)
			}
		})
	}
}

func TestStartPprofServer(t *testing.T) {
	srv, err := StartPprofServer("127.0.0.1:0", nil)
	if err != nil {
		t.Fatalf("StartPprofServer failed: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})

	resp, err := http.Get("http://" + srv.Addr + "/debug/pprof/heap")
	if err != nil {
		t.Fatalf("GET /debug/pprof/heap failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /debug/pprof/heap returned status %d, want %d", resp.StatusCode, http.StatusOK)
	}

	// Second bind on the same address must fail.
	if _, err := StartPprofServer(srv.Addr, nil); err == nil {
		t.Fatalf("expected bind error for already-in-use address %s", srv.Addr)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
}
