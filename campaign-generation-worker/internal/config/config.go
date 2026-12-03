// Package config loads and validates the worker configuration from environment variables.
//
// All variables are prefixed with GW_, except OPENAI_API_KEY (the name used by the
// OpenAI tooling). Durations use Go syntax ("180s", "10m").
//
// Durations are given in real-world values. TIME_SCALE only divides the
// provider-related ones (LLM timeout, breaker open time, text task deadline); see
// the scaled accessors in timing.go and docs/design.md §5.6.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/url"
	"strconv"
	"time"

	"github.com/caarlos0/env/v11"
)

// Provider selects the LLM implementation.
type Provider string

// Supported LLM providers.
const (
	ProviderSimulated Provider = "simulated"
	ProviderOpenAI    Provider = "openai"
)

// Config is the full worker configuration.
type Config struct {
	LogLevel slog.Level `env:"GW_LOG_LEVEL" envDefault:"info"`
	// TimeScale divides provider-related durations (60 in the demo).
	TimeScale float64 `env:"GW_TIME_SCALE" envDefault:"1"`
	// Concurrency is the prefetch of each consumer (D20).
	Concurrency int `env:"GW_CONCURRENCY" envDefault:"1"`
	// HTTPAddr is the listen address of the health and metrics server.
	HTTPAddr      string        `env:"GW_HTTP_ADDR" envDefault:":8080"`
	ShutdownGrace time.Duration `env:"GW_SHUTDOWN_GRACE" envDefault:"30s"`
	// DBPath is the SQLite task log, shared by the replicas on a named volume.
	DBPath string `env:"GW_DB_PATH" envDefault:"/data/generation.db"`

	AMQP       AMQP
	Services   Services
	HTTPClient HTTPClient
	LLM        LLM
	OpenAI     OpenAI
	Tasks      Tasks
}

// AMQP holds the RabbitMQ connection settings. The URL is built from separate
// variables so that the password never sits in a plain string.
type AMQP struct {
	Host      string        `env:"GW_AMQP_HOST" envDefault:"rabbitmq"`
	Port      int           `env:"GW_AMQP_PORT" envDefault:"5672"`
	User      string        `env:"GW_AMQP_USER,required,notEmpty"`
	Password  Secret        `env:"GW_AMQP_PASSWORD,required,notEmpty"`
	VHost     string        `env:"GW_AMQP_VHOST" envDefault:"/"`
	Heartbeat time.Duration `env:"GW_AMQP_HEARTBEAT" envDefault:"30s"`
	// ConfirmTimeout bounds the wait for the broker's publisher confirm. Not scaled.
	ConfirmTimeout time.Duration `env:"GW_AMQP_CONFIRM_TIMEOUT" envDefault:"5s"`
}

// URL returns the connection URL, password included. Never log it: use RedactedURL.
func (a AMQP) URL() string {
	return a.url(url.UserPassword(a.User, a.Password.Reveal()))
}

// RedactedURL returns the connection URL with the password masked.
func (a AMQP) RedactedURL() string {
	return a.url(url.UserPassword(a.User, redacted))
}

func (a AMQP) url(user *url.Userinfo) string {
	// The vhost is a single path segment: "/" must be sent as "%2F".
	return "amqp://" + user.String() + "@" + net.JoinHostPort(a.Host, strconv.Itoa(a.Port)) +
		"/" + url.PathEscape(a.VHost)
}

// Services holds the base URLs of the internal HTTP dependencies. They only come
// from the environment, never from messages (no SSRF).
type Services struct {
	BestPracticesURL string `env:"GW_BEST_PRACTICES_URL,required,notEmpty"`
	AuthCompanyURL   string `env:"GW_AUTH_COMPANY_URL,required,notEmpty"`
	FileServiceURL   string `env:"GW_FILE_SERVICE_URL,required,notEmpty"`
}

// HTTPClient holds the timeouts of internal HTTP calls. They are not scaled.
type HTTPClient struct {
	ConnectTimeout        time.Duration `env:"GW_HTTP_CONNECT_TIMEOUT" envDefault:"2s"`
	ResponseHeaderTimeout time.Duration `env:"GW_HTTP_RESPONSE_HEADER_TIMEOUT" envDefault:"5s"`
	// TransferTimeout bounds the upload of a package and the download of one
	// file. A text asset upload is bounded by ResponseHeaderTimeout instead
	// (see MinTextTaskDeadline).
	TransferTimeout time.Duration `env:"GW_HTTP_TRANSFER_TIMEOUT" envDefault:"20s"`
}

// LLM holds the provider-independent LLM settings.
type LLM struct {
	Provider Provider `env:"GW_LLM_PROVIDER" envDefault:"simulated"`
	// Timeout is the real-world timeout of one LLM call (scaled).
	Timeout time.Duration `env:"GW_LLM_TIMEOUT" envDefault:"180s"`
	// TimeoutMin is the floor of the scaled timeout.
	TimeoutMin time.Duration `env:"GW_LLM_TIMEOUT_MIN" envDefault:"6s"`
	// BreakerOpenDuration is the real-world open time of the circuit breaker (scaled).
	BreakerOpenDuration time.Duration `env:"GW_BREAKER_OPEN_DURATION" envDefault:"30s"`
	// SimControlFile drives the simulator at runtime (simulated provider only).
	SimControlFile string `env:"GW_SIM_CONTROL_FILE" envDefault:"/data/sim-control.json"`
}

// OpenAI holds the settings of the real provider.
type OpenAI struct {
	APIKey Secret `env:"OPENAI_API_KEY"`
	Model  string `env:"GW_OPENAI_MODEL"`
	// Temperature is sent when set (0 to 2); unset leaves the model default,
	// which some reasoning models require.
	Temperature *float64 `env:"GW_OPENAI_TEMPERATURE"`
}

// Tasks holds the per-attempt deadlines.
type Tasks struct {
	// TextDeadline is the real-world deadline of one text attempt, end to end (scaled).
	TextDeadline time.Duration `env:"GW_TEXT_TASK_DEADLINE" envDefault:"10m"`
	// TextDeadlineMin is the floor of the scaled text deadline.
	TextDeadlineMin time.Duration `env:"GW_TEXT_TASK_DEADLINE_MIN" envDefault:"30s"`
	// PackageDeadline is the deadline of one packaging attempt. Not scaled (I/O bound).
	PackageDeadline time.Duration `env:"GW_PACKAGE_TASK_DEADLINE" envDefault:"120s"`
}

// Load reads the configuration from the process environment and validates it.
func Load() (Config, error) {
	return load(env.Options{})
}

// LoadFrom reads the configuration from the given variables only (tests, tools).
func LoadFrom(vars map[string]string) (Config, error) {
	return load(env.Options{Environment: vars})
}

func load(opts env.Options) (Config, error) {
	cfg, err := env.ParseAsWithOptions[Config](opts)
	if err != nil {
		return Config{}, fmt.Errorf("config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, fmt.Errorf("config: %w", err)
	}
	return cfg, nil
}

// Validate checks the values and the time model invariants. Error messages name
// the variable but never echo secret values.
func (c Config) Validate() error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if math.IsNaN(c.TimeScale) || math.IsInf(c.TimeScale, 0) || c.TimeScale <= 0 {
		add("GW_TIME_SCALE must be a positive number, got %v", c.TimeScale)
	}
	if c.Concurrency < 1 || c.Concurrency > maxConcurrency {
		add("GW_CONCURRENCY must be between 1 and %d, got %d", maxConcurrency, c.Concurrency)
	}
	if _, _, err := net.SplitHostPort(c.HTTPAddr); err != nil {
		add("GW_HTTP_ADDR must be host:port, got %q", c.HTTPAddr)
	}
	if c.DBPath == "" {
		add("GW_DB_PATH must not be empty")
	}

	if c.AMQP.Host == "" {
		add("GW_AMQP_HOST must not be empty")
	}
	if c.AMQP.Port < 1 || c.AMQP.Port > 65535 {
		add("GW_AMQP_PORT must be between 1 and 65535, got %d", c.AMQP.Port)
	}
	if c.AMQP.VHost == "" {
		add("GW_AMQP_VHOST must not be empty")
	}

	for _, f := range []struct{ name, raw string }{
		{"GW_BEST_PRACTICES_URL", c.Services.BestPracticesURL},
		{"GW_AUTH_COMPANY_URL", c.Services.AuthCompanyURL},
		{"GW_FILE_SERVICE_URL", c.Services.FileServiceURL},
	} {
		if err := checkBaseURL(f.raw); err != nil {
			add("%s %w", f.name, err)
		}
	}

	switch c.LLM.Provider {
	case ProviderSimulated:
		// The floor must leave room for a normal simulated call (D11).
		if c.LLM.TimeoutMin < 2*SimulatorMaxLatency {
			add("GW_LLM_TIMEOUT_MIN must be at least 2 x the simulator max latency (%s), got %s",
				2*SimulatorMaxLatency, c.LLM.TimeoutMin)
		}
	case ProviderOpenAI:
		if !c.OpenAI.APIKey.IsSet() {
			add("OPENAI_API_KEY is required when GW_LLM_PROVIDER=openai")
		}
		if c.OpenAI.Model == "" {
			add("GW_OPENAI_MODEL is required when GW_LLM_PROVIDER=openai")
		}
		if t := c.OpenAI.Temperature; t != nil && (math.IsNaN(*t) || *t < 0 || *t > 2) {
			add("GW_OPENAI_TEMPERATURE must be between 0 and 2, got %v", *t)
		}
	default:
		add("GW_LLM_PROVIDER must be %q or %q, got %q", ProviderSimulated, ProviderOpenAI, c.LLM.Provider)
	}

	for _, f := range []struct {
		name string
		d    time.Duration
	}{
		{"GW_SHUTDOWN_GRACE", c.ShutdownGrace},
		{"GW_AMQP_HEARTBEAT", c.AMQP.Heartbeat},
		{"GW_AMQP_CONFIRM_TIMEOUT", c.AMQP.ConfirmTimeout},
		{"GW_HTTP_CONNECT_TIMEOUT", c.HTTPClient.ConnectTimeout},
		{"GW_HTTP_RESPONSE_HEADER_TIMEOUT", c.HTTPClient.ResponseHeaderTimeout},
		{"GW_HTTP_TRANSFER_TIMEOUT", c.HTTPClient.TransferTimeout},
		{"GW_LLM_TIMEOUT", c.LLM.Timeout},
		{"GW_LLM_TIMEOUT_MIN", c.LLM.TimeoutMin},
		{"GW_BREAKER_OPEN_DURATION", c.LLM.BreakerOpenDuration},
		{"GW_TEXT_TASK_DEADLINE", c.Tasks.TextDeadline},
		{"GW_TEXT_TASK_DEADLINE_MIN", c.Tasks.TextDeadlineMin},
		{"GW_PACKAGE_TASK_DEADLINE", c.Tasks.PackageDeadline},
	} {
		if f.d <= 0 {
			add("%s must be a positive duration, got %s", f.name, f.d)
		}
	}

	// Checked only when the inputs are sane, to avoid a cascade of derived errors.
	// Every step of a text attempt has its own timeout (timing.go), so this
	// bound holds by construction: the deadline never cuts a step that is still
	// within its timeout.
	if len(errs) == 0 {
		if need := c.MinTextTaskDeadline(); c.TextTaskDeadline() <= need {
			add("text task deadline (%s after scaling) must exceed %d LLM calls (%s each) + %d HTTP calls (%s each) = %s; "+
				"raise GW_TEXT_TASK_DEADLINE or GW_TEXT_TASK_DEADLINE_MIN",
				c.TextTaskDeadline(), llmCallsPerTextAttempt, c.LLMTimeout(),
				httpCallsPerTextAttempt, c.HTTPClient.ResponseHeaderTimeout, need)
		}
	}

	return errors.Join(errs...)
}

const maxConcurrency = 64

// checkBaseURL accepts absolute http(s) URLs without credentials, query or fragment.
func checkBaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("is not a valid URL")
	}
	switch {
	case u.Scheme != "http" && u.Scheme != "https":
		return errors.New("must use http or https")
	case u.Host == "":
		return errors.New("must include a host")
	case u.User != nil:
		return errors.New("must not contain credentials")
	case u.RawQuery != "" || u.Fragment != "":
		return errors.New("must not contain a query or fragment")
	}
	return nil
}

// LogValue implements slog.LogValuer: only safe, useful fields, secrets as presence flags.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("logLevel", c.LogLevel.String()),
		slog.Float64("timeScale", c.TimeScale),
		slog.Int("concurrency", c.Concurrency),
		slog.String("httpAddr", c.HTTPAddr),
		slog.String("dbPath", c.DBPath),
		slog.String("amqpURL", c.AMQP.RedactedURL()),
		slog.String("bestPracticesURL", c.Services.BestPracticesURL),
		slog.String("authCompanyURL", c.Services.AuthCompanyURL),
		slog.String("fileServiceURL", c.Services.FileServiceURL),
		slog.String("llmProvider", string(c.LLM.Provider)),
		slog.String("openaiModel", c.OpenAI.Model),
		slog.Any("openaiTemperature", c.OpenAI.Temperature),
		slog.Bool("openaiKeySet", c.OpenAI.APIKey.IsSet()),
		slog.Group("effective",
			slog.String("llmTimeout", c.LLMTimeout().String()),
			slog.String("breakerOpen", c.BreakerOpenDuration().String()),
			slog.String("textTaskDeadline", c.TextTaskDeadline().String()),
			slog.String("packageTaskDeadline", c.Tasks.PackageDeadline.String()),
		),
	)
}
