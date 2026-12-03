package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/config"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/observability/health"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/observability/metrics"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/store"
)

var quietLogger = slog.New(slog.NewJSONHandler(io.Discard, nil))

func localListener(t *testing.T) net.Listener {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	return ln
}

// httpGet returns the status and body of GET url.
func httpGet(t *testing.T, url string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(body)
}

// TestRunWithoutBroker runs the whole worker against a closed port: the probes
// and the metrics answer while it retries, and it stops cleanly.
func TestRunWithoutBroker(t *testing.T) {
	cfg, err := config.LoadFrom(map[string]string{
		"GW_AMQP_HOST":          "127.0.0.1",
		"GW_AMQP_PORT":          "1", // nothing listens there
		"GW_AMQP_USER":          "generation-worker",
		"GW_AMQP_PASSWORD":      "amqp-pass-0123456789",
		"GW_DB_PATH":            filepath.Join(t.TempDir(), "generation.db"),
		"GW_BEST_PRACTICES_URL": "http://best-practices:8080",
		"GW_AUTH_COMPANY_URL":   "http://auth-company:8080",
		"GW_FILE_SERVICE_URL":   "http://file-service:8080",
	})
	require.NoError(t, err)
	ln := localListener(t)
	base := "http://" + ln.Addr().String()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg, quietLogger, Options{Replica: "test", Listener: ln}) }()

	// The listener is already open: requests wait for the server to start.
	code, _ := httpGet(t, base+health.LivePath)
	assert.Equal(t, http.StatusOK, code, "live while connecting")

	code, body := httpGet(t, base+health.ReadyPath)
	assert.Equal(t, http.StatusServiceUnavailable, code)
	var ready health.Response
	require.NoError(t, json.Unmarshal([]byte(body), &ready))
	assert.Equal(t, []string{"amqp", "topology", "consumers"}, ready.Failed, "the task log is writable")

	code, body = httpGet(t, base+metricsPath)
	assert.Equal(t, http.StatusOK, code)
	assert.Contains(t, body, "gw_amqp_connected 0")
	assert.Contains(t, body, "gw_build_info{")
	assert.Contains(t, body, `gw_tasks_in_flight{task_type="TEXT_GENERATION"} 0`)

	cancel()
	select {
	case err := <-done:
		require.NoError(t, err, "a stop while connecting is clean")
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop")
	}
	var d net.Dialer
	_, err = d.DialContext(t.Context(), "tcp", ln.Addr().String())
	assert.Error(t, err, "the http server is stopped")
}

func TestRunFailsOnTakenPort(t *testing.T) {
	ln := localListener(t)
	defer func() { _ = ln.Close() }()
	cfg, err := config.LoadFrom(map[string]string{
		"GW_HTTP_ADDR":          ln.Addr().String(),
		"GW_AMQP_USER":          "generation-worker",
		"GW_AMQP_PASSWORD":      "amqp-pass-0123456789",
		"GW_DB_PATH":            filepath.Join(t.TempDir(), "generation.db"),
		"GW_BEST_PRACTICES_URL": "http://best-practices:8080",
		"GW_AUTH_COMPANY_URL":   "http://auth-company:8080",
		"GW_FILE_SERVICE_URL":   "http://file-service:8080",
	})
	require.NoError(t, err)

	err = Run(t.Context(), cfg, quietLogger, Options{Replica: "test"})
	require.ErrorContains(t, err, "http server")
}

func TestReadinessCheckers(t *testing.T) {
	taskLog, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "generation.db"))
	require.NoError(t, err)
	w := &worker{taskLog: taskLog}
	h := newHTTPHandler(metrics.New(metrics.Build{}, w.conn.connected), w.readinessCheckers(), quietLogger)

	failed := func() []string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, health.ReadyPath, nil))
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		var body health.Response
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		return body.Failed
	}

	assert.Equal(t, []string{"amqp", "topology", "consumers"}, failed(), "not connected yet")
	w.consuming.Store(true)
	assert.Equal(t, []string{"amqp", "topology"}, failed())
	w.consuming.Store(false)
	require.NoError(t, taskLog.Close())
	assert.Equal(t, []string{"sqlite", "amqp", "topology", "consumers"}, failed(), "task log closed")
}

func TestServeHTTP(t *testing.T) {
	t.Run("stops when asked", func(t *testing.T) {
		ln := localListener(t)
		stop := make(chan struct{})
		done := make(chan error, 1)
		go func() { done <- serveHTTP(ln, health.Live(), stop) }()

		code, _ := httpGet(t, "http://"+ln.Addr().String())
		assert.Equal(t, http.StatusOK, code)
		close(stop)
		require.NoError(t, <-done)
	})

	t.Run("reports a failing listener", func(t *testing.T) {
		ln := localListener(t)
		require.NoError(t, ln.Close())
		err := serveHTTP(ln, health.Live(), make(chan struct{}))
		require.ErrorContains(t, err, "http server")
	})
}
