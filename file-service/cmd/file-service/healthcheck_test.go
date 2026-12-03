package main

import (
	"bytes"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/httpapi"
)

func TestReadyURL(t *testing.T) {
	tests := []struct {
		addr string
		want string
	}{
		{"", "http://127.0.0.1:8080/health/ready"},
		{":8080", "http://127.0.0.1:8080/health/ready"},
		{"0.0.0.0:9090", "http://127.0.0.1:9090/health/ready"},
		{"[::]:8080", "http://127.0.0.1:8080/health/ready"},
		{"127.0.0.1:18080", "http://127.0.0.1:18080/health/ready"},
		{"file-service:8080", "http://file-service:8080/health/ready"},
	}
	for _, tt := range tests {
		got, err := readyURL(tt.addr)
		if err != nil || got != tt.want {
			t.Errorf("readyURL(%q) = %q, %v; want %q", tt.addr, got, err, tt.want)
		}
	}
	if _, err := readyURL("8080"); err == nil {
		t.Error("readyURL accepted an address without a port separator")
	}
}

// serveReady starts a server answering status on /health/ready and returns
// its listen address.
func serveReady(t *testing.T, status int) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+httpapi.ReadyPath, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

func TestHealthcheck(t *testing.T) {
	t.Run("ready", func(t *testing.T) {
		var stderr bytes.Buffer
		if code := healthcheck(serveReady(t, http.StatusOK), &stderr); code != exitOK {
			t.Errorf("exit code = %d, stderr = %s", code, stderr.String())
		}
	})

	t.Run("not ready", func(t *testing.T) {
		var stderr bytes.Buffer
		code := healthcheck(serveReady(t, http.StatusServiceUnavailable), &stderr)
		if code != exitError || !strings.Contains(stderr.String(), "answered 503") {
			t.Errorf("exit code = %d, stderr = %s", code, stderr.String())
		}
	})

	t.Run("nothing listening", func(t *testing.T) {
		var lc net.ListenConfig
		ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := ln.Addr().String()
		_ = ln.Close()
		var stderr bytes.Buffer
		if code := healthcheck(addr, &stderr); code != exitError {
			t.Errorf("exit code = %d, want %d", code, exitError)
		}
	})

	t.Run("bad address", func(t *testing.T) {
		var stderr bytes.Buffer
		if code := healthcheck("not-an-address", &stderr); code != exitError || !strings.Contains(stderr.String(), "FS_HTTP_ADDR") {
			t.Errorf("exit code = %d, stderr = %s", code, stderr.String())
		}
	})
}

// The sub-command is reachable from the command line and reads FS_HTTP_ADDR.
func TestRunHealthcheckCommand(t *testing.T) {
	t.Setenv("FS_HTTP_ADDR", serveReady(t, http.StatusOK))
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"healthcheck"}, &stdout, &stderr); code != exitOK {
		t.Errorf("exit code = %d, stderr = %s", code, stderr.String())
	}
}
