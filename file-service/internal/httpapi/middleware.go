package httpapi

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/observability/logging"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/observability/metrics"
)

// routeUnmatched is the route logged for requests that match no pattern, so
// that the route stays a small, fixed set of values.
const routeUnmatched = "unmatched"

// accessLog writes one line per request (method, route pattern, status and
// duration) and records the same in the metrics. It never logs the query
// string (it can hold a download token) nor any header.
//
// Successful probes and scrapes are logged at debug level only: they come
// every few seconds from each replica's healthcheck and from Prometheus.
func accessLog(m *metrics.Metrics) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			sw := &statusWriter{ResponseWriter: w}

			// Deferred: an aborted response (http.ErrAbortHandler) is logged too.
			defer func() {
				route, status, took := route(r), sw.Status(), time.Since(start)
				level := slog.LevelInfo
				switch {
				case status >= http.StatusInternalServerError:
					level = slog.LevelError
				case status < http.StatusBadRequest && isProbe(route):
					level = slog.LevelDebug
				}
				logging.FromContext(r.Context()).LogAttrs(r.Context(), level, "http request",
					slog.String(logging.KeyMethod, r.Method),
					slog.String(logging.KeyRoute, route),
					slog.Int(logging.KeyStatus, status),
					slog.Int64(logging.KeyDurationMs, took.Milliseconds()),
				)
				m.HTTPRequest(route, r.Method, status, took)
			}()
			next.ServeHTTP(sw, r)
		})
	}
}

// isProbe reports whether route is called by machines on a timer.
func isProbe(route string) bool {
	return route == LivePath || route == ReadyPath || route == MetricsPath
}

// route returns the path of the matched pattern ("/health/live"), never the
// real URL. ServeMux sets r.Pattern on the request it receives, so the
// middlewares between accessLog and the mux must not replace the request.
func route(r *http.Request) string {
	if r.Pattern == "" {
		return routeUnmatched
	}
	if _, path, ok := strings.Cut(r.Pattern, " "); ok {
		return path
	}
	return r.Pattern
}

// recoverPanics turns a panic into a 500 INTERNAL_ERROR envelope, logged with
// its stack. If the response has already started, it aborts the connection
// instead (http.ErrAbortHandler), as a 500 can no longer be sent.
func recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sw := &statusWriter{ResponseWriter: w}
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			if err, ok := v.(error); ok && errors.Is(err, http.ErrAbortHandler) {
				panic(v) // net/http's way to abort a response on purpose
			}
			logging.FromContext(r.Context()).ErrorContext(r.Context(), "panic recovered",
				slog.String("panic", fmt.Sprint(v)),
				slog.String("stack", string(debug.Stack())),
			)
			if sw.status == 0 {
				WriteError(sw, r, domain.ErrInternal)
				return
			}
			// The response has started: abort the connection, so that the client
			// sees a broken transfer and not a short body that looks complete.
			panic(http.ErrAbortHandler)
		}()
		next.ServeHTTP(sw, r)
	})
}

// statusWriter records the status code sent by the handler.
type statusWriter struct {
	http.ResponseWriter
	status int // 0 until the header is written
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 && code >= 200 { // 1xx are informational, more headers follow
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the real writer (deadlines, flush).
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Status returns the status sent, or 200 when the handler wrote nothing.
func (w *statusWriter) Status() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}
