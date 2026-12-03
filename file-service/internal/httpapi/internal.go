package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/observability/logging"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/observability/metrics"
)

// Headers set by Traefik on every request it forwards. An internal route never
// sees them in normal operation: the backend services call it directly.
var forwardedHeaders = []string{"X-Forwarded-For", "X-Forwarded-Host"}

// statusClientClosedRequest is the status recorded for a request whose client
// went away before the answer (nginx convention). Nobody receives it: it only
// appears in our access log and metrics, where it must not look like a 500.
const statusClientClosedRequest = 499

// internalOnly protects an /internal route (D12). These routes have no
// authentication in the MVP and trust the backend network, so a request that
// came through the gateway must never reach them: it is answered 404, as if
// the route did not exist. This only compensates a routing mistake; Traefik
// is configured to route /api/v1/files alone.
func (a *api) internalOnly(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, name := range forwardedHeaders {
			if _, forwarded := r.Header[name]; forwarded {
				logging.FromContext(r.Context()).WarnContext(r.Context(),
					"internal route called through a proxy, refused",
					logging.Event("internal_route_forwarded"))
				a.opts.Metrics.SecurityEvent(metrics.SecurityForwarded)
				WriteError(w, r, errRouteNotFound)
				return
			}
		}
		next(w, r)
	})
}

// fail answers a failed request with the JSON error envelope. When the client
// itself cancelled the request there is nobody to answer: the failure is
// recorded as 499 instead of being logged as an internal error.
func (a *api) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
		logging.FromContext(r.Context()).InfoContext(r.Context(), "request cancelled by the client")
		w.WriteHeader(statusClientClosedRequest)
		return
	}
	WriteError(w, r, err)
}
