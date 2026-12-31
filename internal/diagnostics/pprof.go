package diagnostics

import (
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"strings"
	"time"
)

const (
	// DefaultAPIAddr is the default loopback address for the API pprof server.
	DefaultAPIAddr = "127.0.0.1:6060"
	// DefaultWorkerAddr is the default loopback address for the worker pprof server.
	DefaultWorkerAddr = "127.0.0.1:6061"
)

// EnabledFromEnv reports whether pprof diagnostics are explicitly enabled.
// It defaults to false and returns true only when PPROF_ENABLED is set to "true".
func EnabledFromEnv() bool {
	return strings.TrimSpace(os.Getenv("PPROF_ENABLED")) == "true"
}

// AddrFromEnv returns the value of PPROF_ADDR if set and non-empty after trimming
// whitespace, otherwise it returns fallback.
func AddrFromEnv(fallback string) string {
	if addr := strings.TrimSpace(os.Getenv("PPROF_ADDR")); addr != "" {
		return addr
	}
	return fallback
}

// NewPprofMux returns an isolated ServeMux with standard Go pprof and trace handlers.
// Mutex and block profiling rates are intentionally left at their default (0 / disabled)
// so there is no permanent profiling overhead.
func NewPprofMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	return mux
}

// StartPprofServer binds addr and serves pprof endpoints in the background.
// WriteTimeout is intentionally omitted so long-running CPU profiles and
// execution traces are not interrupted mid-stream.
// The caller is responsible for shutting down the returned server.
func StartPprofServer(addr string, logger *slog.Logger) (*http.Server, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}

	srv := &http.Server{
		Addr:              ln.Addr().String(),
		Handler:           NewPprofMux(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			if logger != nil {
				logger.Error("pprof server failed", "addr", srv.Addr, "error", err)
			}
		}
	}()

	if logger != nil {
		logger.Info("pprof server listening", "addr", srv.Addr)
	}

	return srv, nil
}
