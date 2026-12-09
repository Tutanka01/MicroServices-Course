// Package httpapi is the HTTP layer of the File Service: routes, middlewares,
// the JSON error envelope of plan §3.1 and the server settings of §7.
//
// Every route (public, internal, health, metrics) is served on one port (D16).
package httpapi

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/auth"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/config"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/files"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/observability/metrics"
)

// Options holds what the handlers need.
type Options struct {
	// Logger is the base logger. Each request gets a child carrying its correlationId.
	Logger *slog.Logger
	// Files holds the use cases behind the file routes. When it is nil, only
	// the health routes are served (tests of the middlewares).
	Files *files.Service
	// Users verifies the user JWT of the public routes (RS256, JWT_CONTRACT.md).
	Users *auth.UserVerifier
	// Links issues and verifies the personal download tokens (D10).
	Links *auth.LinkTokens
	// Metrics records what the handlers do. Nil records nothing.
	Metrics *metrics.Metrics
	// Ready lists the dependencies probed by /health/ready.
	Ready []ReadyCheck
	// Draining reports that the service is shutting down: /health/ready then
	// answers 503 so that no new request is routed to this replica.
	Draining func() bool
	// UploadTimeout bounds one upload, from the first byte to the answer (§7).
	// Zero means config.UploadDeadline; tests use shorter values.
	UploadTimeout time.Duration
}

// api holds the handlers and their dependencies.
type api struct {
	opts Options
}

// NewHandler returns the root handler of the service: every route behind the
// common middlewares.
func NewHandler(opts Options) http.Handler {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.UploadTimeout <= 0 {
		opts.UploadTimeout = config.UploadDeadline
	}
	if opts.Files != nil && (opts.Users == nil || opts.Links == nil) {
		// A wiring mistake, not a runtime condition: the public routes would
		// have nothing to check their tokens with.
		panic("httpapi: Options.Users and Options.Links are required with Options.Files")
	}
	a := &api{opts: opts}
	mux := http.NewServeMux()
	a.routes(mux)
	return withMiddlewares(router{mux: mux}, opts.Logger, opts.Metrics)
}

// routes registers every endpoint, with Go 1.22 method and path patterns.
func (a *api) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+LivePath, a.live)
	mux.HandleFunc("GET "+ReadyPath, a.ready)
	if a.opts.Metrics != nil {
		mux.Handle("GET "+MetricsPath, a.opts.Metrics.Handler())
	}
	if a.opts.Files == nil {
		return
	}

	// Internal routes: backend network only, never routed by Traefik (D12).
	mux.Handle("POST /internal/v1/files", a.internalOnly(a.storeFile))
	mux.Handle("GET /internal/v1/files/{fileId}", a.internalOnly(a.fileReference))
	mux.Handle("GET /internal/v1/files/{fileId}/content", a.internalOnly(a.fileContent)) // GET also matches HEAD
	mux.Handle("POST /internal/v1/files/{fileId}/download-links", a.internalOnly(a.createDownloadLink))
	mux.Handle("DELETE /internal/v1/files", a.internalOnly(a.deleteFiles))
	mux.Handle("DELETE /internal/v1/companies/{companyId}/files", a.internalOnly(a.deleteCompanyFiles))

	// Public routes: the only ones Traefik routes (PathPrefix(/api/v1/files)).
	mux.HandleFunc("GET /api/v1/files/{fileId}/download", a.downloadFile)
	mux.HandleFunc("POST /api/v1/files/logos", a.uploadLogo)
}

// withMiddlewares wraps h, outermost first: correlation ID (needed by the
// others), access log and request metrics (they see the final status,
// including a recovered panic), panic recovery.
func withMiddlewares(h http.Handler, logger *slog.Logger, m *metrics.Metrics) http.Handler {
	return correlate(logger)(accessLog(m)(recoverPanics(h)))
}

// router serves the registered routes, and answers unknown routes (404) and
// methods (405) with the JSON envelope instead of the plain-text answers of
// ServeMux.
type router struct {
	mux *http.ServeMux
}

func (rt router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h, pattern := rt.mux.Handler(r)
	if pattern != "" {
		rt.mux.ServeHTTP(w, r) // sets r.Pattern and the path values
		return
	}

	// No pattern: h is the mux's own 404, 405 or redirect handler. Run it on a
	// probe to learn which status (and Allow header) it would send.
	probe := &probeWriter{header: http.Header{}}
	h.ServeHTTP(probe, r)
	if probe.status == http.StatusMethodNotAllowed {
		w.Header().Set("Allow", probe.header.Get("Allow"))
		WriteError(w, r, errMethodNotAllowed)
		return
	}
	WriteError(w, r, errRouteNotFound)
}

// probeWriter records the status and headers of a response and drops its body.
type probeWriter struct {
	header http.Header
	status int
}

func (p *probeWriter) Header() http.Header         { return p.header }
func (p *probeWriter) Write(b []byte) (int, error) { return len(b), nil }
func (p *probeWriter) WriteHeader(code int)        { p.status = code }
