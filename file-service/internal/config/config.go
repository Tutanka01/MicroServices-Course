// Package config loads and validates the File Service configuration from
// environment variables (implementation plan §7.1).
//
// Every variable is prefixed with FS_. Durations use Go syntax ("15m", "720h"),
// sizes are in bytes. There is no global time scale (D17): the demo compose
// file sets shorter durations explicitly.
//
// Validation only checks values. It does not open the JWT public key or contact
// MinIO; those checks belong to the components that use them.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
)

// UploadDeadline is the read deadline of one upload request (§7). It is not
// configurable; FS_PENDING_TIMEOUT must exceed it, otherwise the janitor could
// remove an upload that is still running.
const UploadDeadline = 60 * time.Second

// MinSecretBytes is the minimum length of FS_DOWNLOAD_TOKEN_SECRET (HS256 key, §6.1).
const MinSecretBytes = 32

// Config is the full service configuration.
type Config struct {
	// HTTPAddr is the listen address of the single HTTP port (D16).
	HTTPAddr string     `env:"FS_HTTP_ADDR" envDefault:":8080"`
	LogLevel slog.Level `env:"FS_LOG_LEVEL" envDefault:"info"`
	// DBPath is the SQLite file, shared by the replicas on a named volume.
	DBPath string `env:"FS_DB_PATH" envDefault:"/data/file.db"`

	MinIO     MinIO
	Auth      Auth
	Lifecycle Lifecycle
	MaxBytes  MaxBytes
}

// MinIO holds the object storage settings. The service never uses root
// credentials: the keys belong to the dedicated "file-service" user (D14).
type MinIO struct {
	// Endpoint is host:port, without scheme.
	Endpoint  string `env:"FS_MINIO_ENDPOINT" envDefault:"minio:9000"`
	AccessKey Secret `env:"FS_MINIO_ACCESS_KEY,required,notEmpty"`
	SecretKey Secret `env:"FS_MINIO_SECRET_KEY,required,notEmpty"`
	Bucket    string `env:"FS_MINIO_BUCKET" envDefault:"brightfield-files"`
	// UseTLS is false on the internal Docker network.
	UseTLS bool `env:"FS_MINIO_USE_TLS" envDefault:"false"`
}

// Auth holds the token settings (§6.1, D10).
type Auth struct {
	// JWTPublicKeyPath is the PEM file of the auth-service public key (RS256).
	JWTPublicKeyPath string `env:"FS_JWT_PUBLIC_KEY_PATH,required,notEmpty"`
	// DownloadTokenSecret signs the personal download tokens (HS256).
	DownloadTokenSecret Secret `env:"FS_DOWNLOAD_TOKEN_SECRET,required,notEmpty"`
	// DownloadLinkTTL is the validity of a download link. Not shortened in the demo (D17).
	DownloadLinkTTL time.Duration `env:"FS_DOWNLOAD_LINK_TTL" envDefault:"15m"`
}

// Lifecycle holds the janitor settings (§5.4).
type Lifecycle struct {
	// Retention is the lifetime of briefs, assets and packages (BR8). Logos are kept.
	Retention       time.Duration `env:"FS_RETENTION" envDefault:"720h"`
	JanitorInterval time.Duration `env:"FS_JANITOR_INTERVAL" envDefault:"1h"`
	// PendingTimeout is the age after which a PENDING upload is considered abandoned.
	PendingTimeout time.Duration `env:"FS_PENDING_TIMEOUT" envDefault:"15m"`
}

// MaxBytes holds the size limit of each kind, in bytes (§3.2). The defaults
// match domain.DefaultLimits.
type MaxBytes struct {
	Brief   int64 `env:"FS_MAX_BRIEF_BYTES" envDefault:"20971520"`    // 20 MiB
	Asset   int64 `env:"FS_MAX_ASSET_BYTES" envDefault:"104857600"`   // 100 MiB
	Package int64 `env:"FS_MAX_PACKAGE_BYTES" envDefault:"209715200"` // 200 MiB
	Logo    int64 `env:"FS_MAX_LOGO_BYTES" envDefault:"2097152"`      // 2 MiB
}

// Limits returns the size limits as the domain expects them.
func (c Config) Limits() domain.Limits {
	return domain.Limits{
		Brief:   c.MaxBytes.Brief,
		Asset:   c.MaxBytes.Asset,
		Package: c.MaxBytes.Package,
		Logo:    c.MaxBytes.Logo,
	}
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
		return Config{}, fmt.Errorf("config: %w", explain(err))
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, fmt.Errorf("config: %w", err)
	}
	return cfg, nil
}

// bucketName is a simplified S3 bucket name rule: 3 to 63 lowercase letters,
// digits, dots or hyphens, starting and ending with a letter or a digit.
var bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

// Validate checks the values and reports every problem at once. Messages name
// the variable but never echo a secret value.
func (c Config) Validate() error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if _, _, err := net.SplitHostPort(c.HTTPAddr); err != nil {
		add("FS_HTTP_ADDR must be host:port or :port, got %q", c.HTTPAddr)
	}
	if strings.TrimSpace(c.DBPath) == "" {
		add("FS_DB_PATH must not be empty")
	}

	if host, _, err := net.SplitHostPort(c.MinIO.Endpoint); err != nil || host == "" {
		add("FS_MINIO_ENDPOINT must be host:port without scheme, got %q", c.MinIO.Endpoint)
	}
	if !bucketName.MatchString(c.MinIO.Bucket) {
		add("FS_MINIO_BUCKET must be a valid bucket name (3-63 chars: a-z, 0-9, '.', '-'), got %q", c.MinIO.Bucket)
	}

	if len(c.Auth.DownloadTokenSecret.Reveal()) < MinSecretBytes {
		add("FS_DOWNLOAD_TOKEN_SECRET must be at least %d bytes (for example: openssl rand -base64 48)", MinSecretBytes)
	}

	for _, f := range []struct {
		name string
		d    time.Duration
	}{
		{"FS_DOWNLOAD_LINK_TTL", c.Auth.DownloadLinkTTL},
		{"FS_RETENTION", c.Lifecycle.Retention},
		{"FS_JANITOR_INTERVAL", c.Lifecycle.JanitorInterval},
		{"FS_PENDING_TIMEOUT", c.Lifecycle.PendingTimeout},
	} {
		if f.d <= 0 {
			add("%s must be a positive duration, got %s", f.name, f.d)
		}
	}
	if c.Lifecycle.PendingTimeout > 0 && c.Lifecycle.PendingTimeout <= UploadDeadline {
		add("FS_PENDING_TIMEOUT must be greater than the upload deadline (%s), got %s",
			UploadDeadline, c.Lifecycle.PendingTimeout)
	}

	for _, f := range []struct {
		name string
		n    int64
	}{
		{"FS_MAX_BRIEF_BYTES", c.MaxBytes.Brief},
		{"FS_MAX_ASSET_BYTES", c.MaxBytes.Asset},
		{"FS_MAX_PACKAGE_BYTES", c.MaxBytes.Package},
		{"FS_MAX_LOGO_BYTES", c.MaxBytes.Logo},
	} {
		if f.n <= 0 {
			add("%s must be a positive number of bytes, got %d", f.name, f.n)
		}
	}

	return errors.Join(errs...)
}

// LogValue implements slog.LogValuer: useful fields only, secrets as presence flags.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("httpAddr", c.HTTPAddr),
		slog.String("logLevel", c.LogLevel.String()),
		slog.String("dbPath", c.DBPath),
		slog.String("minioEndpoint", c.MinIO.Endpoint),
		slog.String("minioBucket", c.MinIO.Bucket),
		slog.Bool("minioUseTLS", c.MinIO.UseTLS),
		slog.Bool("minioAccessKeySet", c.MinIO.AccessKey.IsSet()),
		slog.Bool("minioSecretKeySet", c.MinIO.SecretKey.IsSet()),
		slog.String("jwtPublicKeyPath", c.Auth.JWTPublicKeyPath),
		slog.Bool("downloadTokenSecretSet", c.Auth.DownloadTokenSecret.IsSet()),
		slog.String("downloadLinkTTL", c.Auth.DownloadLinkTTL.String()),
		slog.String("retention", c.Lifecycle.Retention.String()),
		slog.String("janitorInterval", c.Lifecycle.JanitorInterval.String()),
		slog.String("pendingTimeout", c.Lifecycle.PendingTimeout.String()),
		slog.Group("maxBytes",
			slog.Int64("brief", c.MaxBytes.Brief),
			slog.Int64("asset", c.MaxBytes.Asset),
			slog.Int64("package", c.MaxBytes.Package),
			slog.Int64("logo", c.MaxBytes.Logo),
		),
	)
}

// explain rewrites the parse errors of the env library so that they name the
// variable (FS_RETENTION) instead of the Go field (Retention). Other errors
// (missing or empty required variable) already name it.
func explain(err error) error {
	var agg env.AggregateError
	if !errors.As(err, &agg) {
		return err
	}
	errs := make([]error, 0, len(agg.Errors))
	for _, e := range agg.Errors {
		var pe env.ParseError
		if errors.As(e, &pe) {
			e = fmt.Errorf("%s has an invalid value: %w", envKey(reflect.TypeFor[Config](), pe.Name), pe.Err)
		}
		errs = append(errs, e)
	}
	return errors.Join(errs...)
}

// envKey returns the variable name of the field called name in t or in its
// nested structs, or name itself if there is none.
func envKey(t reflect.Type, name string) string {
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Name == name {
			if key, _, _ := strings.Cut(f.Tag.Get("env"), ","); key != "" {
				return key
			}
		}
		if f.Type.Kind() == reflect.Struct {
			if key := envKey(f.Type, name); key != name {
				return key
			}
		}
	}
	return name
}
