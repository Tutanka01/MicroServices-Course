package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
)

// Fake values, used to prove that they never show up in any output.
const (
	fakeAccessKey   = "fake-access-key-4f1c"
	fakeSecretKey   = "fake-minio-secret-9b2e7d41"                  // gitleaks:allow
	fakeTokenSecret = "fake-download-token-secret-0123456789abcdef" // gitleaks:allow
)

// minimalEnv holds only the variables without a default.
func minimalEnv() map[string]string {
	return map[string]string{
		"FS_MINIO_ACCESS_KEY":      fakeAccessKey,
		"FS_MINIO_SECRET_KEY":      fakeSecretKey,
		"FS_JWT_PUBLIC_KEY_PATH":   "/run/secrets/jwt-public.pem",
		"FS_DOWNLOAD_TOKEN_SECRET": fakeTokenSecret,
	}
}

func envWith(overrides map[string]string) map[string]string {
	env := minimalEnv()
	maps.Copy(env, overrides)
	return env
}

func mustLoad(t *testing.T, vars map[string]string) Config {
	t.Helper()
	cfg, err := LoadFrom(vars)
	if err != nil {
		t.Fatalf("LoadFrom() error = %v", err)
	}
	return cfg
}

func TestLoadDefaults(t *testing.T) {
	cfg := mustLoad(t, minimalEnv())

	checks := []struct {
		name      string
		got, want any
	}{
		{"HTTPAddr", cfg.HTTPAddr, ":8080"},
		{"LogLevel", cfg.LogLevel, slog.LevelInfo},
		{"DBPath", cfg.DBPath, "/data/file.db"},
		{"MinIO.Endpoint", cfg.MinIO.Endpoint, "minio:9000"},
		{"MinIO.Bucket", cfg.MinIO.Bucket, "brightfield-files"},
		{"MinIO.UseTLS", cfg.MinIO.UseTLS, false},
		{"MinIO.AccessKey", cfg.MinIO.AccessKey.Reveal(), fakeAccessKey},
		{"MinIO.SecretKey", cfg.MinIO.SecretKey.Reveal(), fakeSecretKey},
		{"Auth.JWTPublicKeyPath", cfg.Auth.JWTPublicKeyPath, "/run/secrets/jwt-public.pem"},
		{"Auth.DownloadTokenSecret", cfg.Auth.DownloadTokenSecret.Reveal(), fakeTokenSecret},
		{"Auth.DownloadLinkTTL", cfg.Auth.DownloadLinkTTL, 15 * time.Minute},
		{"Lifecycle.Retention", cfg.Lifecycle.Retention, 30 * 24 * time.Hour},
		{"Lifecycle.JanitorInterval", cfg.Lifecycle.JanitorInterval, time.Hour},
		{"Lifecycle.PendingTimeout", cfg.Lifecycle.PendingTimeout, 15 * time.Minute},
		{"Limits", cfg.Limits(), domain.DefaultLimits()},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}
}

// The values of the demo compose file (§7.1) must be accepted.
func TestLoadOverrides(t *testing.T) {
	cfg := mustLoad(t, envWith(map[string]string{
		"FS_HTTP_ADDR":         "127.0.0.1:18080",
		"FS_LOG_LEVEL":         "debug",
		"FS_MINIO_USE_TLS":     "true",
		"FS_RETENTION":         "12h",
		"FS_JANITOR_INTERVAL":  "1m",
		"FS_PENDING_TIMEOUT":   "2m",
		"FS_MAX_LOGO_BYTES":    "1048576",
		"FS_MAX_PACKAGE_BYTES": "1000",
	}))

	if cfg.HTTPAddr != "127.0.0.1:18080" || cfg.LogLevel != slog.LevelDebug || !cfg.MinIO.UseTLS {
		t.Errorf("unexpected values: addr=%q level=%v tls=%v", cfg.HTTPAddr, cfg.LogLevel, cfg.MinIO.UseTLS)
	}
	if cfg.Lifecycle.Retention != 12*time.Hour || cfg.Lifecycle.JanitorInterval != time.Minute ||
		cfg.Lifecycle.PendingTimeout != 2*time.Minute {
		t.Errorf("unexpected lifecycle: %+v", cfg.Lifecycle)
	}
	want := domain.Limits{Brief: domain.DefaultMaxBriefBytes, Asset: domain.DefaultMaxAssetBytes, Package: 1000, Logo: domain.MiB}
	if got := cfg.Limits(); got != want {
		t.Errorf("Limits() = %+v, want %+v", got, want)
	}
}

func TestLoadInvalid(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(env map[string]string)
		wantErr string
	}{
		{"missing minio access key", del("FS_MINIO_ACCESS_KEY"), `"FS_MINIO_ACCESS_KEY" is not set`},
		{"missing minio secret key", del("FS_MINIO_SECRET_KEY"), `"FS_MINIO_SECRET_KEY" is not set`},
		{"missing jwt public key path", del("FS_JWT_PUBLIC_KEY_PATH"), `"FS_JWT_PUBLIC_KEY_PATH" is not set`},
		{"missing download secret", del("FS_DOWNLOAD_TOKEN_SECRET"), `"FS_DOWNLOAD_TOKEN_SECRET" is not set`},
		{"empty minio secret key", set("FS_MINIO_SECRET_KEY", ""), `"FS_MINIO_SECRET_KEY" should not be empty`},
		{"short download secret", set("FS_DOWNLOAD_TOKEN_SECRET", strings.Repeat("x", MinSecretBytes-1)), "FS_DOWNLOAD_TOKEN_SECRET must be at least 32 bytes"},
		{"unknown log level", set("FS_LOG_LEVEL", "loud"), "FS_LOG_LEVEL has an invalid value"},
		{"unparsable duration", set("FS_RETENTION", "30 days"), "FS_RETENTION has an invalid value"},
		{"unparsable size", set("FS_MAX_BRIEF_BYTES", "20MiB"), "FS_MAX_BRIEF_BYTES has an invalid value"},
		{"unparsable bool", set("FS_MINIO_USE_TLS", "maybe"), "FS_MINIO_USE_TLS has an invalid value"},
		{"bad http addr", set("FS_HTTP_ADDR", "8080"), "FS_HTTP_ADDR must be host:port"},
		{"empty db path", set("FS_DB_PATH", " "), "FS_DB_PATH must not be empty"},
		{"minio endpoint with scheme", set("FS_MINIO_ENDPOINT", "http://minio:9000"), "FS_MINIO_ENDPOINT must be host:port"},
		{"minio endpoint without host", set("FS_MINIO_ENDPOINT", ":9000"), "FS_MINIO_ENDPOINT must be host:port"},
		{"bad bucket name", set("FS_MINIO_BUCKET", "Brightfield_Files"), "FS_MINIO_BUCKET must be a valid bucket name"},
		{"zero link ttl", set("FS_DOWNLOAD_LINK_TTL", "0s"), "FS_DOWNLOAD_LINK_TTL must be a positive duration"},
		{"negative retention", set("FS_RETENTION", "-1h"), "FS_RETENTION must be a positive duration"},
		{"zero janitor interval", set("FS_JANITOR_INTERVAL", "0s"), "FS_JANITOR_INTERVAL must be a positive duration"},
		{"zero pending timeout", set("FS_PENDING_TIMEOUT", "0s"), "FS_PENDING_TIMEOUT must be a positive duration"},
		{"pending timeout equal to upload deadline", set("FS_PENDING_TIMEOUT", UploadDeadline.String()), "FS_PENDING_TIMEOUT must be greater than the upload deadline"},
		{"pending timeout below upload deadline", set("FS_PENDING_TIMEOUT", "30s"), "FS_PENDING_TIMEOUT must be greater than the upload deadline"},
		{"zero brief size", set("FS_MAX_BRIEF_BYTES", "0"), "FS_MAX_BRIEF_BYTES must be a positive number of bytes"},
		{"negative asset size", set("FS_MAX_ASSET_BYTES", "-1"), "FS_MAX_ASSET_BYTES must be a positive number of bytes"},
		{"zero package size", set("FS_MAX_PACKAGE_BYTES", "0"), "FS_MAX_PACKAGE_BYTES must be a positive number of bytes"},
		{"zero logo size", set("FS_MAX_LOGO_BYTES", "0"), "FS_MAX_LOGO_BYTES must be a positive number of bytes"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := minimalEnv()
			tt.mutate(env)

			_, err := LoadFrom(env)

			if err == nil {
				t.Fatal("LoadFrom() error = nil, want an error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("LoadFrom() error = %q, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestLoadReportsAllErrors(t *testing.T) {
	_, err := LoadFrom(envWith(map[string]string{
		"FS_HTTP_ADDR":        "nope",
		"FS_JANITOR_INTERVAL": "0s",
		"FS_MAX_LOGO_BYTES":   "0",
	}))
	if err == nil {
		t.Fatal("LoadFrom() error = nil, want an error")
	}
	for _, want := range []string{"FS_HTTP_ADDR", "FS_JANITOR_INTERVAL", "FS_MAX_LOGO_BYTES"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %s", err, want)
		}
	}
}

// No formatting path may reveal a secret.
func TestSecretsAreRedacted(t *testing.T) {
	cfg := mustLoad(t, minimalEnv())

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	logger.Info("loaded", "config", cfg)
	logger.Info("loaded", "minio", cfg.MinIO, "auth", cfg.Auth, "secret", cfg.Auth.DownloadTokenSecret)

	jsonCfg, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}

	outputs := map[string]string{
		"%v":         fmt.Sprintf("%v", cfg),
		"%+v":        fmt.Sprintf("%+v", cfg),
		"%#v":        fmt.Sprintf("%#v", cfg),
		"%s secret":  fmt.Sprintf("key=%s", cfg.MinIO.SecretKey),
		"%q secret":  fmt.Sprintf("%q", cfg.Auth.DownloadTokenSecret),
		"%x secret":  fmt.Sprintf("%x", cfg.Auth.DownloadTokenSecret),
		"%+v minio":  fmt.Sprintf("%+v", cfg.MinIO),
		"%+v auth":   fmt.Sprintf("%+v", &cfg.Auth),
		"json":       string(jsonCfg),
		"slog":       logs.String(),
		"error text": fmt.Sprint(cfg.Validate()),
	}
	for name, out := range outputs {
		for _, secret := range []string{fakeAccessKey, fakeSecretKey, fakeTokenSecret} {
			if strings.Contains(out, secret) {
				t.Errorf("%s output reveals a secret: %s", name, out)
			}
		}
	}
	if !strings.Contains(logs.String(), `"downloadTokenSecretSet":true`) {
		t.Errorf("config log should flag the secret as set: %s", logs.String())
	}
	if !strings.Contains(logs.String(), `"secret":"[redacted]"`) {
		t.Errorf("a secret logged directly should print [redacted]: %s", logs.String())
	}
}

func TestValidationErrorsDoNotLeakSecrets(t *testing.T) {
	short := "short-secret-value" // gitleaks:allow
	_, err := LoadFrom(envWith(map[string]string{
		"FS_DOWNLOAD_TOKEN_SECRET": short,
		"FS_MINIO_ENDPOINT":        "bad",
	}))
	if err == nil {
		t.Fatal("LoadFrom() error = nil, want an error")
	}
	for _, secret := range []string{short, fakeAccessKey, fakeSecretKey} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error reveals a secret: %v", err)
		}
	}
}

func TestEnvKey(t *testing.T) {
	tests := []struct{ field, want string }{
		{"HTTPAddr", "FS_HTTP_ADDR"},
		{"Retention", "FS_RETENTION"},
		{"Logo", "FS_MAX_LOGO_BYTES"},
		{"Unknown", "Unknown"},
	}
	for _, tt := range tests {
		if got := envKey(reflect.TypeFor[Config](), tt.field); got != tt.want {
			t.Errorf("envKey(%q) = %q, want %q", tt.field, got, tt.want)
		}
	}
}

func del(key string) func(map[string]string) {
	return func(env map[string]string) { delete(env, key) }
}

func set(key, value string) func(map[string]string) {
	return func(env map[string]string) { env[key] = value }
}
