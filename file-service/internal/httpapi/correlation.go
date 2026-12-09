package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"regexp"
	"uuid"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/observability/logging"
)

// HeaderCorrelationID carries the correlation ID between services (SAD §4.5).
const HeaderCorrelationID = "X-Correlation-ID"

// validCorrelationID accepts the IDs other services send (UUIDs, "c0a8-41f2-job_789")
// and refuses anything that could break a log line or a header, or flood the logs.
var validCorrelationID = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

type correlationKey struct{}

// WithCorrelationID returns a copy of ctx carrying the correlation ID.
func WithCorrelationID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, correlationKey{}, id)
}

// CorrelationID returns the correlation ID of the request, or "" if there is none.
func CorrelationID(ctx context.Context) string {
	id, _ := ctx.Value(correlationKey{}).(string)
	return id
}

// newCorrelationID returns a random UUID (crypto-secure random source).
func newCorrelationID() string { return uuid.New().String() }

// correlate reads X-Correlation-ID, or generates one when it is absent or
// malformed, then puts it in the context, in a request logger and in the
// response header.
func correlate(base *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			received := r.Header.Get(HeaderCorrelationID)
			id := received
			if !validCorrelationID.MatchString(id) {
				id = newCorrelationID()
			}

			logger := base.With(slog.String(logging.KeyCorrelationID, id))
			if received != "" && id != received {
				// The bad value itself is not logged: it is untrusted input.
				logger.WarnContext(r.Context(), "invalid correlation id replaced", slog.Int("length", len(received)))
			}

			ctx := logging.WithLogger(WithCorrelationID(r.Context(), id), logger)
			w.Header().Set(HeaderCorrelationID, id)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
