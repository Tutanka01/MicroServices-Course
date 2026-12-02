package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{name: "version", args: []string{"version"}, wantCode: exitOK, wantStdout: "generation-worker"},
		{name: "version flag", args: []string{"--version"}, wantCode: exitOK, wantStdout: "generation-worker"},
		{name: "help", args: []string{"help"}, wantCode: exitOK, wantStdout: "Usage:"},
		{name: "no command", args: nil, wantCode: exitUsage, wantStderr: "Usage:"},
		{name: "unknown command", args: []string{"nope"}, wantCode: exitUsage, wantStderr: `unknown command "nope"`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			code := run(tt.args, &stdout, &stderr)

			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			if !strings.Contains(stdout.String(), tt.wantStdout) {
				t.Errorf("stdout = %q, want it to contain %q", stdout.String(), tt.wantStdout)
			}
			if !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tt.wantStderr)
			}
		})
	}
}

func TestRunWorkerInvalidConfig(t *testing.T) {
	t.Setenv("GW_AMQP_USER", "")

	var stdout, stderr bytes.Buffer
	code := run([]string{"run"}, &stdout, &stderr)

	if code != exitError {
		t.Errorf("exit code = %d, want %d", code, exitError)
	}
	if !strings.Contains(stderr.String(), "GW_AMQP_USER") {
		t.Errorf("stderr = %q, want it to name GW_AMQP_USER", stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want nothing logged before the config is valid", stdout.String())
	}
}

func TestRunWorkerLogsStartup(t *testing.T) {
	const password = "amqp-pass-0123456789"
	t.Setenv("GW_AMQP_USER", "generation-worker")
	t.Setenv("GW_AMQP_PASSWORD", password)
	t.Setenv("GW_BEST_PRACTICES_URL", "http://best-practices:8080")
	t.Setenv("GW_AUTH_COMPANY_URL", "http://auth-company:8080")
	t.Setenv("GW_FILE_SERVICE_URL", "http://file-service:8080")
	t.Setenv("GW_DB_PATH", filepath.Join(t.TempDir(), "generation.db"))
	// The HTTP port is taken: the worker logs its startup, then fails at once
	// (it would retry an unreachable broker forever).
	taken := httptest.NewServer(http.NotFoundHandler())
	defer taken.Close()
	t.Setenv("GW_HTTP_ADDR", taken.Listener.Addr().String())

	var stdout, stderr bytes.Buffer
	code := run([]string{"run"}, &stdout, &stderr)

	if code != exitError {
		t.Errorf("exit code = %d, want %d (port taken)", code, exitError)
	}
	out := stdout.String()
	for _, want := range []string{`"message":"worker starting"`, `"service":"generation-worker"`, `"amqpURL":`, `"message":"worker failed"`} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout = %q, want it to contain %q", out, want)
		}
	}
	if strings.Contains(out, password) {
		t.Errorf("stdout leaks the AMQP password: %q", out)
	}
}
