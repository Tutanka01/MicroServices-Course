package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Fake values, used to prove that they are never printed.
const (
	fakeSecretKey   = "fake-minio-secret-9b2e7d41"                  // gitleaks:allow
	fakeTokenSecret = "fake-download-token-secret-0123456789abcdef" // gitleaks:allow
)

// setValidEnv sets a complete, valid configuration for the test.
func setValidEnv(t *testing.T) {
	t.Helper()
	for k, v := range map[string]string{
		"FS_HTTP_ADDR":             "127.0.0.1:0",
		"FS_LOG_LEVEL":             "info",
		"FS_DB_PATH":               filepath.Join(t.TempDir(), "file.db"),
		"FS_MINIO_ACCESS_KEY":      "file-service",
		"FS_MINIO_SECRET_KEY":      fakeSecretKey,
		"FS_JWT_PUBLIC_KEY_PATH":   writePublicKey(t),
		"FS_DOWNLOAD_TOKEN_SECRET": fakeTokenSecret,
	} {
		t.Setenv(k, v)
	}
	// serve installs its logger as the default one: restore it afterwards.
	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })
}

// testKey is generated once: the tests never use a committed key.
var testKey = sync.OnceValue(func() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
})

// writePublicKey writes the public key of the fake auth service as a PEM file.
func writePublicKey(t *testing.T) string {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(&testKey().PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "jwt_public.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunCommands(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{name: "version", args: []string{"version"}, wantCode: exitOK, wantStdout: "file-service"},
		{name: "version flag", args: []string{"--version"}, wantCode: exitOK, wantStdout: "file-service"},
		{name: "help", args: []string{"help"}, wantCode: exitOK, wantStdout: "Usage:"},
		{name: "unknown command", args: []string{"nope"}, wantCode: exitUsage, wantStderr: `unknown command "nope"`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			code := run(t.Context(), tt.args, &stdout, &stderr)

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

func TestRunConfigError(t *testing.T) {
	short := "short-secret-value" // gitleaks:allow
	tests := []struct {
		name    string
		args    []string
		key     string
		value   string
		wantErr string
	}{
		{"default command, missing variable", nil, "FS_MINIO_ACCESS_KEY", "", `"FS_MINIO_ACCESS_KEY" should not be empty`},
		{"run, missing variable", []string{"run"}, "FS_MINIO_ACCESS_KEY", "", `"FS_MINIO_ACCESS_KEY" should not be empty`},
		{"default command, short secret", nil, "FS_DOWNLOAD_TOKEN_SECRET", short, "FS_DOWNLOAD_TOKEN_SECRET must be at least 32 bytes"},
		{"run, short secret", []string{"run"}, "FS_DOWNLOAD_TOKEN_SECRET", short, "FS_DOWNLOAD_TOKEN_SECRET must be at least 32 bytes"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setValidEnv(t)
			t.Setenv(tt.key, tt.value)
			var stdout, stderr bytes.Buffer

			code := run(t.Context(), tt.args, &stdout, &stderr)

			if code != exitError {
				t.Errorf("exit code = %d, want %d", code, exitError)
			}
			if !strings.HasPrefix(stderr.String(), "file-service: config: ") || !strings.Contains(stderr.String(), tt.wantErr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tt.wantErr)
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout = %q, want nothing before the logger exists", stdout.String())
			}
			for _, secret := range []string{short, fakeSecretKey} {
				if strings.Contains(stderr.String(), secret) {
					t.Errorf("stderr reveals a secret: %s", stderr.String())
				}
			}
		})
	}
}

// A cancelled context is what SIGTERM produces: the server starts, then stops cleanly.
func TestRunStartsAndStops(t *testing.T) {
	setValidEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var stdout, stderr bytes.Buffer

	code := run(ctx, []string{"run"}, &stdout, &stderr)

	if code != exitOK {
		t.Fatalf("exit code = %d, want %d; stderr: %s; stdout: %s", code, exitOK, stderr.String(), stdout.String())
	}
	logs := stdout.String()
	for _, want := range []string{
		`"msg":"file-service starting"`,
		`"downloadTokenSecretSet":true`,
		`"msg":"http server listening"`,
		`"msg":"http server shutting down"`,
		`"msg":"file-service stopped"`,
		`"service":"file-service"`,
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs do not contain %s:\n%s", want, logs)
		}
	}
	for _, secret := range []string{fakeSecretKey, fakeTokenSecret} {
		if strings.Contains(logs, secret) {
			t.Errorf("logs reveal a secret:\n%s", logs)
		}
	}
}

// A service that cannot verify tokens must not start.
func TestRunPublicKeyError(t *testing.T) {
	setValidEnv(t)
	t.Setenv("FS_JWT_PUBLIC_KEY_PATH", filepath.Join(t.TempDir(), "absent.pem"))
	var stdout, stderr bytes.Buffer

	code := run(t.Context(), []string{"run"}, &stdout, &stderr)

	if code != exitError {
		t.Errorf("exit code = %d, want %d", code, exitError)
	}
	if !strings.Contains(stdout.String(), `"msg":"cannot load the JWT public key"`) {
		t.Errorf("logs = %s, want a public key error", stdout.String())
	}
	if strings.Contains(stdout.String(), `"msg":"http server listening"`) {
		t.Error("the server started without a public key")
	}
}

func TestRunListenError(t *testing.T) {
	setValidEnv(t)
	var lc net.ListenConfig
	busy, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = busy.Close() }()
	t.Setenv("FS_HTTP_ADDR", busy.Addr().String())
	var stdout, stderr bytes.Buffer

	code := run(t.Context(), []string{"run"}, &stdout, &stderr)

	if code != exitError {
		t.Errorf("exit code = %d, want %d", code, exitError)
	}
	if !strings.Contains(stdout.String(), `"msg":"cannot listen"`) {
		t.Errorf("logs = %s, want a cannot listen error", stdout.String())
	}
}
