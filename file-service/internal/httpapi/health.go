package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
)

// Paths of the operational routes.
const (
	LivePath    = "/health/live"
	ReadyPath   = "/health/ready"
	MetricsPath = "/metrics"
)

// ReadyTimeout bounds every readiness check (§7). The checks run together, so
// the probe answers within this time even when every dependency hangs; the
// Docker healthcheck timeout (3 s) is above it.
const ReadyTimeout = 2 * time.Second

// ReadyCheck is one dependency probed by /health/ready.
type ReadyCheck struct {
	// Name appears in the logs when the check fails ("sqlite", "minio").
	Name string
	// Check returns nil when the dependency can be used. It must honour ctx.
	Check func(ctx context.Context) error
}

type healthBody struct {
	Status string `json:"status"`
}

// live answers 200 as long as the process can serve HTTP (SAD Table 12).
func (a *api) live(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, healthBody{Status: "ok"})
}

// ready answers 200 when the service can do its work: every check passes and
// the service is not shutting down. Otherwise 503, which takes this replica
// out of the gateway's rotation. The body never names the failing dependency;
// the logs do.
func (a *api) ready(w http.ResponseWriter, r *http.Request) {
	if a.opts.Draining != nil && a.opts.Draining() {
		WriteError(w, r, fmt.Errorf("%w: shutting down", domain.ErrServiceUnavailable))
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), ReadyTimeout)
	defer cancel()
	failed := make([]string, len(a.opts.Ready))
	var wg sync.WaitGroup
	for i, c := range a.opts.Ready {
		wg.Go(func() {
			if err := c.Check(ctx); err != nil {
				failed[i] = c.Name + ": " + err.Error()
			}
		})
	}
	wg.Wait()

	failed = slices.DeleteFunc(failed, func(s string) bool { return s == "" })
	if len(failed) > 0 {
		WriteError(w, r, fmt.Errorf("%w: not ready: %s", domain.ErrServiceUnavailable, strings.Join(failed, "; ")))
		return
	}
	writeJSON(w, http.StatusOK, healthBody{Status: "ok"})
}
