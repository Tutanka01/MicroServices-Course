// Package health serves the liveness and readiness probes.
//
//   - /health/live answers 200 while the process serves HTTP. The Docker
//     HEALTHCHECK targets it (D19): a RabbitMQ outage must not restart the
//     container.
//   - /health/ready answers 200 only when every injected Checker passes, else
//     503 with the names of the failing checks (never their error text).
//
// The checks are injected as functions: this package imports neither
// messaging nor store.
package health

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"
)

// Paths of the probes.
const (
	LivePath  = "/health/live"
	ReadyPath = "/health/ready"
)

// Checker is one readiness check. Check returns nil when the dependency is usable.
type Checker struct {
	Name  string
	Check func(ctx context.Context) error
}

// Response is the JSON body of both probes.
type Response struct {
	Status string `json:"status"` // "ok" or "unavailable"
	// Failed names the failing checks (readiness only).
	Failed []string `json:"failed,omitempty"`
}

// Status values.
const (
	StatusOK          = "ok"
	StatusUnavailable = "unavailable"
)

// Live answers 200 as long as the process can serve HTTP.
func Live() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, Response{Status: StatusOK})
	})
}

// Ready runs every checker, each bounded by timeout, and answers 200 when all
// pass, else 503 naming the failing checks. Failures are logged at debug
// level with their error: the probe is polled, the body stays minimal.
func Ready(checkers []Checker, timeout time.Duration, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()

		var failed []string
		for _, c := range checkers {
			if err := c.Check(ctx); err != nil {
				failed = append(failed, c.Name)
				logger.Debug("readiness check failed", slog.String("check", c.Name), slog.String("error", err.Error()))
			}
		}
		if len(failed) > 0 {
			writeJSON(w, http.StatusServiceUnavailable, Response{Status: StatusUnavailable, Failed: failed})
			return
		}
		writeJSON(w, http.StatusOK, Response{Status: StatusOK})
	})
}

// Register adds both probes to mux (GET only).
func Register(mux *http.ServeMux, checkers []Checker, timeout time.Duration, logger *slog.Logger) {
	mux.Handle("GET "+LivePath, Live())
	mux.Handle("GET "+ReadyPath, Ready(checkers, timeout, logger))
}

func writeJSON(w http.ResponseWriter, code int, body Response) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}
