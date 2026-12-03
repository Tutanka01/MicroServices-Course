package config_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/config"
)

const (
	fakeAPIKey   = "sk-test-0123456789abcdef" // gitleaks:allow (fake key, used to prove redaction)
	fakePassword = "amqp-pass-0123456789"
)

// minimalEnv holds only the variables without a default.
func minimalEnv() map[string]string {
	return map[string]string{
		"GW_AMQP_USER":          "generation-worker",
		"GW_AMQP_PASSWORD":      fakePassword,
		"GW_BEST_PRACTICES_URL": "http://best-practices:8080",
		"GW_AUTH_COMPANY_URL":   "http://auth-company:8080",
		"GW_FILE_SERVICE_URL":   "http://file-service:8080",
	}
}

func envWith(overrides map[string]string) map[string]string {
	env := minimalEnv()
	maps.Copy(env, overrides)
	return env
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := config.LoadFrom(minimalEnv())
	require.NoError(t, err)

	assert.Equal(t, slog.LevelInfo, cfg.LogLevel)
	assert.InDelta(t, 1.0, cfg.TimeScale, 0)
	assert.Equal(t, 1, cfg.Concurrency)
	assert.Equal(t, ":8080", cfg.HTTPAddr)
	assert.Equal(t, 30*time.Second, cfg.ShutdownGrace)
	assert.Equal(t, "/data/generation.db", cfg.DBPath)

	assert.Equal(t, "rabbitmq", cfg.AMQP.Host)
	assert.Equal(t, 5672, cfg.AMQP.Port)
	assert.Equal(t, "/", cfg.AMQP.VHost)
	assert.Equal(t, 30*time.Second, cfg.AMQP.Heartbeat)
	assert.Equal(t, 5*time.Second, cfg.AMQP.ConfirmTimeout)

	assert.Equal(t, 2*time.Second, cfg.HTTPClient.ConnectTimeout)
	assert.Equal(t, 5*time.Second, cfg.HTTPClient.ResponseHeaderTimeout)
	assert.Equal(t, 20*time.Second, cfg.HTTPClient.TransferTimeout)

	assert.Equal(t, config.ProviderSimulated, cfg.LLM.Provider)
	assert.Equal(t, "/data/sim-control.json", cfg.LLM.SimControlFile)
	assert.False(t, cfg.OpenAI.APIKey.IsSet())

	// Real-world values when TIME_SCALE=1.
	assert.Equal(t, 180*time.Second, cfg.LLMTimeout())
	assert.Equal(t, 30*time.Second, cfg.BreakerOpenDuration())
	assert.Equal(t, 10*time.Minute, cfg.TextTaskDeadline())
	assert.Equal(t, 120*time.Second, cfg.Tasks.PackageDeadline)
}

func TestLoadEnvOverrides(t *testing.T) {
	cfg, err := config.LoadFrom(envWith(map[string]string{
		"GW_LOG_LEVEL":   "debug",
		"GW_CONCURRENCY": "4",
		"GW_AMQP_VHOST":  "brightfield",
		"GW_LLM_TIMEOUT": "90s",
	}))
	require.NoError(t, err)

	assert.Equal(t, slog.LevelDebug, cfg.LogLevel)
	assert.Equal(t, 4, cfg.Concurrency)
	assert.Equal(t, "brightfield", cfg.AMQP.VHost)
	assert.Equal(t, 90*time.Second, cfg.LLMTimeout())
}

// Demo timings (implementation plan §3, design.md §5.6).
func TestTimeScaleDemo(t *testing.T) {
	cfg, err := config.LoadFrom(envWith(map[string]string{"GW_TIME_SCALE": "60"}))
	require.NoError(t, err)

	// Scaled values.
	assert.Equal(t, 500*time.Millisecond, cfg.BreakerOpenDuration(), "30s / 60")
	// 180s / 60 = 3s is below the 6s floor.
	assert.Equal(t, 6*time.Second, cfg.LLMTimeout())
	// 10m / 60 = 10s is below the 30s floor.
	assert.Equal(t, 30*time.Second, cfg.TextTaskDeadline())

	// Not scaled.
	assert.Equal(t, 120*time.Second, cfg.Tasks.PackageDeadline)
	assert.Equal(t, 5*time.Second, cfg.HTTPClient.ResponseHeaderTimeout)
	assert.Equal(t, 30*time.Second, cfg.AMQP.Heartbeat)
	assert.Equal(t, 30*time.Second, cfg.ShutdownGrace)
}

// The invariants of D11 must hold for both the real and the demo defaults.
func TestTimeModelInvariants(t *testing.T) {
	for _, scale := range []string{"1", "60"} {
		t.Run("scale="+scale, func(t *testing.T) {
			cfg, err := config.LoadFrom(envWith(map[string]string{"GW_TIME_SCALE": scale}))
			require.NoError(t, err)

			assert.GreaterOrEqual(t, cfg.LLMTimeout(), 2*config.SimulatorMaxLatency,
				"a normal simulated call must never time out")
			assert.Greater(t, cfg.TextTaskDeadline(), cfg.MinTextTaskDeadline(),
				"the text deadline must cover generation + repair + internal calls")
		})
	}
}

func TestLoadFloorsAboveScaledValue(t *testing.T) {
	// When the scaled value is above the floor, the floor has no effect.
	cfg, err := config.LoadFrom(envWith(map[string]string{
		"GW_TIME_SCALE":      "2",
		"GW_LLM_TIMEOUT_MIN": "6s",
	}))
	require.NoError(t, err)
	assert.Equal(t, 90*time.Second, cfg.LLMTimeout())
	assert.Equal(t, 5*time.Minute, cfg.TextTaskDeadline())
}

func TestLoadOpenAI(t *testing.T) {
	cfg, err := config.LoadFrom(envWith(map[string]string{
		"GW_LLM_PROVIDER": "openai",
		"OPENAI_API_KEY":  fakeAPIKey,
		"GW_OPENAI_MODEL": "some-model",
	}))
	require.NoError(t, err)
	assert.Equal(t, config.ProviderOpenAI, cfg.LLM.Provider)
	assert.Equal(t, fakeAPIKey, cfg.OpenAI.APIKey.Reveal())
	assert.Equal(t, "some-model", cfg.OpenAI.Model)
	assert.Nil(t, cfg.OpenAI.Temperature, "unset: the model default")

	cfg, err = config.LoadFrom(envWith(map[string]string{
		"GW_LLM_PROVIDER":       "openai",
		"OPENAI_API_KEY":        fakeAPIKey,
		"GW_OPENAI_MODEL":       "some-model",
		"GW_OPENAI_TEMPERATURE": "0.4",
	}))
	require.NoError(t, err)
	require.NotNil(t, cfg.OpenAI.Temperature)
	assert.InDelta(t, 0.4, *cfg.OpenAI.Temperature, 1e-9)
}

func TestLoadInvalid(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(env map[string]string)
		wantErr string
	}{
		{"missing amqp user", del("GW_AMQP_USER"), "GW_AMQP_USER"},
		{"missing amqp password", del("GW_AMQP_PASSWORD"), "GW_AMQP_PASSWORD"},
		{"empty file service url", set("GW_FILE_SERVICE_URL", ""), "GW_FILE_SERVICE_URL"},
		{"unparsable duration", set("GW_LLM_TIMEOUT", "three minutes"), `invalid duration "three minutes"`},
		{"unparsable level", set("GW_LOG_LEVEL", "loud"), `field "LogLevel"`},
		{"zero time scale", set("GW_TIME_SCALE", "0"), "GW_TIME_SCALE must be a positive number"},
		{"negative time scale", set("GW_TIME_SCALE", "-60"), "GW_TIME_SCALE must be a positive number"},
		{"NaN time scale", set("GW_TIME_SCALE", "NaN"), "GW_TIME_SCALE must be a positive number"},
		{"infinite time scale", set("GW_TIME_SCALE", "+Inf"), "GW_TIME_SCALE must be a positive number"},
		{"zero concurrency", set("GW_CONCURRENCY", "0"), "GW_CONCURRENCY"},
		{"huge concurrency", set("GW_CONCURRENCY", "1000"), "GW_CONCURRENCY"},
		{"bad http addr", set("GW_HTTP_ADDR", "8080"), "GW_HTTP_ADDR"},
		{"bad amqp port", set("GW_AMQP_PORT", "70000"), "GW_AMQP_PORT"},
		{"url without scheme", set("GW_BEST_PRACTICES_URL", "best-practices:8080"), "GW_BEST_PRACTICES_URL must use http or https"},
		{"url with credentials", set("GW_AUTH_COMPANY_URL", "http://u:p@auth-company"), "GW_AUTH_COMPANY_URL must not contain credentials"},
		{"url with query", set("GW_FILE_SERVICE_URL", "http://file-service/?x=1"), "GW_FILE_SERVICE_URL must not contain a query"},
		{"unknown provider", set("GW_LLM_PROVIDER", "gemini"), "GW_LLM_PROVIDER"},
		{"openai without key", setAll(map[string]string{"GW_LLM_PROVIDER": "openai", "GW_OPENAI_MODEL": "m"}), "OPENAI_API_KEY is required"},
		{"openai without model", setAll(map[string]string{"GW_LLM_PROVIDER": "openai", "OPENAI_API_KEY": fakeAPIKey}), "GW_OPENAI_MODEL is required"},
		{"temperature out of range", setAll(map[string]string{
			"GW_LLM_PROVIDER": "openai", "OPENAI_API_KEY": fakeAPIKey, "GW_OPENAI_MODEL": "m", "GW_OPENAI_TEMPERATURE": "2.5",
		}), "GW_OPENAI_TEMPERATURE must be between 0 and 2"},
		{"negative duration", set("GW_SHUTDOWN_GRACE", "-1s"), "GW_SHUTDOWN_GRACE must be a positive duration"},
		{"llm floor below simulator latency", set("GW_LLM_TIMEOUT_MIN", "5s"), "GW_LLM_TIMEOUT_MIN must be at least"},
		{"text deadline too short", setAll(map[string]string{
			"GW_TIME_SCALE":             "60",
			"GW_TEXT_TASK_DEADLINE_MIN": "10s",
		}), "text task deadline"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := minimalEnv()
			tt.mutate(env)
			_, err := config.LoadFrom(env)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestLoadReportsAllErrors(t *testing.T) {
	_, err := config.LoadFrom(envWith(map[string]string{
		"GW_TIME_SCALE":   "0",
		"GW_CONCURRENCY":  "0",
		"GW_LLM_PROVIDER": "nope",
	}))
	require.Error(t, err)
	for _, want := range []string{"GW_TIME_SCALE", "GW_CONCURRENCY", "GW_LLM_PROVIDER"} {
		assert.Contains(t, err.Error(), want)
	}
}

func TestAMQPURL(t *testing.T) {
	a := config.AMQP{Host: "rabbitmq", Port: 5672, User: "worker", Password: "p@ss/word", VHost: "/"}
	assert.Equal(t, "amqp://worker:p%40ss%2Fword@rabbitmq:5672/%2F", a.URL())
	assert.Equal(t, "amqp://worker:%5BREDACTED%5D@rabbitmq:5672/%2F", a.RedactedURL())

	a.VHost = "brightfield"
	assert.Equal(t, "amqp://worker:%5BREDACTED%5D@rabbitmq:5672/brightfield", a.RedactedURL())
}

// No formatting path may reveal a secret.
func TestSecretsAreRedacted(t *testing.T) {
	cfg, err := config.LoadFrom(envWith(map[string]string{
		"GW_LLM_PROVIDER": "openai",
		"OPENAI_API_KEY":  fakeAPIKey,
		"GW_OPENAI_MODEL": "some-model",
	}))
	require.NoError(t, err)

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	logger.Info("loaded", "config", cfg)
	logger.Info("loaded", "key", cfg.OpenAI.APIKey, "password", cfg.AMQP.Password)

	jsonCfg, err := json.Marshal(cfg)
	require.NoError(t, err)

	outputs := map[string]string{
		"%v":         fmt.Sprintf("%v", cfg),
		"%+v":        fmt.Sprintf("%+v", cfg),
		"%#v":        fmt.Sprintf("%#v", cfg),
		"%+v openai": fmt.Sprintf("%+v", cfg.OpenAI),
		"json":       string(jsonCfg),
		"slog":       logs.String(),
		"url":        cfg.AMQP.RedactedURL(),
	}
	for name, out := range outputs {
		assert.NotContains(t, out, fakeAPIKey, name)
		assert.NotContains(t, out, fakePassword, name)
	}
	assert.Contains(t, logs.String(), `"openaiKeySet":true`)
	assert.Contains(t, logs.String(), `"key":"[REDACTED]"`)
}

func TestValidationErrorsDoNotLeakSecrets(t *testing.T) {
	// Break every rule at once, with secrets set.
	_, err := config.LoadFrom(envWith(map[string]string{
		"GW_LLM_PROVIDER": "openai",
		"OPENAI_API_KEY":  fakeAPIKey,
		"GW_TIME_SCALE":   "-1",
		"GW_AMQP_PORT":    "0",
	}))
	require.Error(t, err)
	assert.NotContains(t, err.Error(), fakeAPIKey)
	assert.NotContains(t, err.Error(), fakePassword)
}

func del(key string) func(map[string]string) {
	return func(env map[string]string) { delete(env, key) }
}

func set(key, value string) func(map[string]string) {
	return func(env map[string]string) { env[key] = value }
}

func setAll(kv map[string]string) func(map[string]string) {
	return func(env map[string]string) { maps.Copy(env, kv) }
}
