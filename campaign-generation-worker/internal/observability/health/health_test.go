package health_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/observability/health"
)

var quiet = slog.New(slog.NewJSONHandler(io.Discard, nil))

// get sends GET path to h and returns the status and the decoded body.
func get(t *testing.T, h http.Handler, path string) (int, health.Response, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	var body health.Response
	if rec.Body.Len() > 0 {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	}
	return rec.Code, body, rec.Body.String()
}

func newMux(checkers []health.Checker) *http.ServeMux {
	mux := http.NewServeMux()
	health.Register(mux, checkers, time.Second, quiet)
	return mux
}

func check(name string, err error) health.Checker {
	return health.Checker{Name: name, Check: func(context.Context) error { return err }}
}

// errSecret stands for an internal error whose text must not leak.
var errSecret = errors.New("dial tcp 10.0.0.7:5672: amqp://generation-worker:hunter2@rabbitmq refused")

func TestLive(t *testing.T) {
	// Live does not depend on the checks.
	mux := newMux([]health.Checker{check("amqp", errSecret)})
	code, body, _ := get(t, mux, health.LivePath)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, health.StatusOK, body.Status)
}

func TestReady(t *testing.T) {
	tests := []struct {
		name       string
		sqlite     error
		amqp       error
		topology   error
		wantCode   int
		wantFailed []string
	}{
		{name: "all pass", wantCode: http.StatusOK},
		{name: "sqlite not writable", sqlite: errSecret, wantCode: http.StatusServiceUnavailable, wantFailed: []string{"sqlite"}},
		{name: "amqp disconnected", amqp: errSecret, wantCode: http.StatusServiceUnavailable, wantFailed: []string{"amqp"}},
		{name: "topology incomplete", topology: errSecret, wantCode: http.StatusServiceUnavailable, wantFailed: []string{"topology"}},
		{
			name: "several fail", amqp: errSecret, topology: errSecret,
			wantCode: http.StatusServiceUnavailable, wantFailed: []string{"amqp", "topology"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mux := newMux([]health.Checker{check("sqlite", tt.sqlite), check("amqp", tt.amqp), check("topology", tt.topology)})

			code, body, raw := get(t, mux, health.ReadyPath)

			assert.Equal(t, tt.wantCode, code)
			assert.Equal(t, tt.wantFailed, body.Failed)
			if tt.wantFailed == nil {
				assert.Equal(t, health.StatusOK, body.Status)
			} else {
				assert.Equal(t, health.StatusUnavailable, body.Status)
			}
			assert.NotContains(t, raw, "hunter2", "no internal detail in the body")
			assert.NotContains(t, raw, "10.0.0.7")
		})
	}
}

func TestReadyNoCheckers(t *testing.T) {
	code, _, _ := get(t, newMux(nil), health.ReadyPath)
	assert.Equal(t, http.StatusOK, code)
}

func TestReadyBoundsSlowChecks(t *testing.T) {
	slow := health.Checker{Name: "sqlite", Check: func(ctx context.Context) error {
		<-ctx.Done() // a check stuck on a lock gives up with the request context
		return ctx.Err()
	}}
	mux := http.NewServeMux()
	health.Register(mux, []health.Checker{slow}, 20*time.Millisecond, quiet)

	code, body, _ := get(t, mux, health.ReadyPath)
	assert.Equal(t, http.StatusServiceUnavailable, code)
	assert.Equal(t, []string{"sqlite"}, body.Failed)
}

func TestProbesAreGetOnly(t *testing.T) {
	mux := newMux(nil)
	for _, path := range []string{health.LivePath, health.ReadyPath} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, nil))
		assert.Equal(t, http.StatusMethodNotAllowed, rec.Code, path)
	}
}
