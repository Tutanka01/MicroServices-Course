// Package metrics holds the Prometheus metrics of the File Service (prefix
// fs_, plan §7), on its own registry: no global state, so tests can build as
// many as they need.
//
// Labels never carry a companyId, a fileId, a user or any other unbounded
// value: routes are the patterns of the router, the other labels come from
// fixed lists.
package metrics

import (
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// DurationBuckets are the buckets of HTTP request durations, in seconds. They
// cover a metadata read (milliseconds) and a 200 MiB transfer (the upload
// deadline is 60 s, a download may take minutes).
var DurationBuckets = []float64{0.005, 0.025, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 300}

// Security events (fs_security_events_total).
const (
	SecurityInvalidToken     = "invalid_token"            // 401 on a public route
	SecurityInsufficientRole = "insufficient_role"        // 403: platform_admin on company files
	SecurityForwarded        = "internal_route_forwarded" // an /internal route reached through a proxy
	SecurityDownloadNotFound = "download_not_found"       // 404 on a download: unknown, deleted or foreign file
)

// Janitor run results (fs_janitor_runs_total).
const (
	JanitorOK      = "ok"
	JanitorPartial = "partial" // some objects could not be removed yet
	JanitorError   = "error"   // database error
)

// Build describes the running binary (fs_build_info).
type Build struct {
	Version   string
	GoVersion string
}

// Metrics holds the metrics of the service. A nil *Metrics is valid and
// records nothing, so the components need no "if metrics != nil".
type Metrics struct {
	registry *prometheus.Registry

	httpRequests    *prometheus.CounterVec
	httpDuration    *prometheus.HistogramVec
	bytesUploaded   *prometheus.CounterVec
	bytesDownloaded *prometheus.CounterVec
	filesDeleted    *prometheus.CounterVec
	storageErrors   *prometheus.CounterVec
	securityEvents  *prometheus.CounterVec
	janitorRuns     *prometheus.CounterVec
}

// New registers the metrics on a new registry.
func New(build Build) *Metrics {
	reg := prometheus.NewRegistry()
	m := &Metrics{
		registry: reg,
		httpRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "fs_http_requests_total",
			Help: "HTTP requests by route, method and status.",
		}, []string{"route", "method", "status"}),
		httpDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "fs_http_request_duration_seconds",
			Help:    "Duration of HTTP requests by route, transfers included, in seconds.",
			Buckets: DurationBuckets,
		}, []string{"route"}),
		bytesUploaded: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "fs_bytes_uploaded_total",
			Help: "Bytes of the files stored, by kind.",
		}, []string{"kind"}),
		bytesDownloaded: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "fs_bytes_downloaded_total",
			Help: "Bytes read from the object storage to serve files, by kind.",
		}, []string{"kind"}),
		filesDeleted: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "fs_files_deleted_total",
			Help: "Files that left the visible state, by reason.",
		}, []string{"reason"}),
		storageErrors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "fs_storage_errors_total",
			Help: "Object storage calls that failed because the storage was unavailable, by operation.",
		}, []string{"op"}),
		securityEvents: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "fs_security_events_total",
			Help: "Refused or suspicious requests, by type.",
		}, []string{"type"}),
		janitorRuns: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "fs_janitor_runs_total",
			Help: "Janitor runs of this replica, by result.",
		}, []string{"result"}),
	}
	buildInfo := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "fs_build_info",
		Help: "Build of the running binary; the value is always 1.",
	}, []string{"version", "goversion"})
	buildInfo.WithLabelValues(build.Version, build.GoVersion).Set(1)

	reg.MustRegister(buildInfo, m.httpRequests, m.httpDuration, m.bytesUploaded, m.bytesDownloaded,
		m.filesDeleted, m.storageErrors, m.securityEvents, m.janitorRuns)

	// Make the series that matter for alerts exist from the start, at zero:
	// "no security event" and "no storage error" must be visible, not absent.
	for _, t := range []string{SecurityInvalidToken, SecurityInsufficientRole, SecurityForwarded, SecurityDownloadNotFound} {
		m.securityEvents.WithLabelValues(t)
	}
	for _, r := range []string{JanitorOK, JanitorPartial, JanitorError} {
		m.janitorRuns.WithLabelValues(r)
	}
	return m
}

// Handler serves the metrics in the Prometheus text format.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

// otherMethod replaces a method the service does not know. net/http accepts
// any token as a method, so the raw value would let a client create as many
// series as it likes.
const otherMethod = "other"

var knownMethods = []string{
	http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
	http.MethodPatch, http.MethodDelete, http.MethodOptions,
}

// HTTPRequest records one request. route must be a router pattern (or the
// fixed value used for unmatched requests), never a real path.
func (m *Metrics) HTTPRequest(route, method string, status int, took time.Duration) {
	if m == nil {
		return
	}
	if !slices.Contains(knownMethods, method) {
		method = otherMethod
	}
	m.httpRequests.WithLabelValues(route, method, strconv.Itoa(status)).Inc()
	m.httpDuration.WithLabelValues(route).Observe(took.Seconds())
}

// BytesUploaded records the size of a file that has just been stored.
func (m *Metrics) BytesUploaded(kind string, n int64) {
	if m == nil || n <= 0 {
		return
	}
	m.bytesUploaded.WithLabelValues(kind).Add(float64(n))
}

// BytesDownloaded records the bytes read from the storage for one transfer.
func (m *Metrics) BytesDownloaded(kind string, n int64) {
	if m == nil || n <= 0 {
		return
	}
	m.bytesDownloaded.WithLabelValues(kind).Add(float64(n))
}

// FilesDeleted records n files deleted for a reason (domain.DeleteReason).
func (m *Metrics) FilesDeleted(reason string, n int) {
	if m == nil || n <= 0 {
		return
	}
	m.filesDeleted.WithLabelValues(reason).Add(float64(n))
}

// StorageError records an object storage call that found the storage unavailable.
func (m *Metrics) StorageError(op string) {
	if m == nil {
		return
	}
	m.storageErrors.WithLabelValues(op).Inc()
}

// SecurityEvent records a refused or suspicious request (Security* constants).
func (m *Metrics) SecurityEvent(kind string) {
	if m == nil {
		return
	}
	m.securityEvents.WithLabelValues(kind).Inc()
}

// JanitorRun records one janitor run (Janitor* constants).
func (m *Metrics) JanitorRun(result string) {
	if m == nil {
		return
	}
	m.janitorRuns.WithLabelValues(result).Inc()
}
