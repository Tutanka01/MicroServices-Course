package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/observability/health"
)

// liveServer answers /health/live with code.
func liveServer(t *testing.T, code int) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+health.LivePath, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestHealthcheckCommand(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closedAddr := closed.Listener.Addr().String()
	closed.Close()

	tests := []struct {
		name     string
		addr     string
		wantCode int
	}{
		{name: "healthy", addr: liveServer(t, http.StatusOK).Listener.Addr().String(), wantCode: exitOK},
		{name: "unhealthy", addr: liveServer(t, http.StatusServiceUnavailable).Listener.Addr().String(), wantCode: exitError},
		{name: "nothing listening", addr: closedAddr, wantCode: exitError},
		{name: "invalid address", addr: "no-port", wantCode: exitError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("GW_HTTP_ADDR", tt.addr)
			var stdout, stderr bytes.Buffer

			code := run([]string{"healthcheck"}, &stdout, &stderr)

			assert.Equal(t, tt.wantCode, code)
			assert.Empty(t, stdout.String())
			if tt.wantCode != exitOK {
				assert.True(t, strings.HasPrefix(stderr.String(), "healthcheck: "), stderr.String())
			}
		})
	}
}

func TestProbeTimeout(t *testing.T) {
	stuck := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done() // a stuck process never answers
	}))
	defer stuck.Close()

	err := probe(t.Context(), stuck.URL+health.LivePath, 50*time.Millisecond)
	require.Error(t, err)
}

func TestLiveURL(t *testing.T) {
	tests := map[string]string{
		"":               "http://127.0.0.1:8080/health/live",
		":8080":          "http://127.0.0.1:8080/health/live",
		"0.0.0.0:9000":   "http://127.0.0.1:9000/health/live",
		"[::]:9000":      "http://127.0.0.1:9000/health/live",
		"127.0.0.1:8081": "http://127.0.0.1:8081/health/live",
		"[::1]:8081":     "http://[::1]:8081/health/live",
	}
	for addr, want := range tests {
		got, err := liveURL(addr)
		require.NoError(t, err, addr)
		assert.Equal(t, want, got, addr)
	}
}
