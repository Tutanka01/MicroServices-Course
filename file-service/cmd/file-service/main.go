// Command file-service is the Brightfield File Service.
//
// It is the only component that touches the object storage (SAD ADR-06): it stores
// briefs, generated assets, packages and logos per company, streams them back to
// internal services, and serves personal, short-lived downloads to users.
//
// Usage:
//
//	file-service [run]        load the configuration (FS_* variables) and serve HTTP
//	                          until SIGINT or SIGTERM (default command)
//	file-service healthcheck  probe /health/ready of the server running in the same
//	                          container; exit 0 when it answers 200
//	file-service version      print version information
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/auth"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/buildinfo"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/config"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/files"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/httpapi"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/janitor"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/observability/logging"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/observability/metrics"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/storage"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/store"
)

// startupTimeout bounds the opening of the database (waiting for the other
// replica to finish its migration included).
const startupTimeout = 30 * time.Second

// handlerCleanupTimeout is how long the process waits, after the HTTP server
// has stopped, for the handlers cut by the end of the grace period. With the
// 25 s of the server it stays under the 30 s stop_grace_period of the container.
const handlerCleanupTimeout = 4 * time.Second

const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// After the first signal, a second one kills the process at once instead of
	// waiting for the end of the grace period.
	context.AfterFunc(ctx, stop)

	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// run dispatches the sub-command and returns the process exit code.
// It is separated from main so that it can be tested without exiting.
// Cancelling ctx stops the server gracefully.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	command := "run"
	if len(args) > 0 {
		command = args[0]
	}

	switch command {
	case "run":
		return serve(ctx, stdout, stderr)
	case "healthcheck":
		return healthcheck(os.Getenv("FS_HTTP_ADDR"), stderr)
	case "version", "--version", "-v":
		_, _ = fmt.Fprintln(stdout, buildinfo.Get())
		return exitOK
	case "help", "--help", "-h":
		printUsage(stdout)
		return exitOK
	default:
		_, _ = fmt.Fprintf(stderr, "unknown command %q\n\n", command)
		printUsage(stderr)
		return exitUsage
	}
}

// serve loads the configuration and serves HTTP until ctx is cancelled.
// Logs go to stdout as JSON; a configuration error goes to stderr as plain
// text, before any logger exists. Neither ever contains a secret value.
func serve(ctx context.Context, stdout, stderr io.Writer) int {
	cfg, err := config.Load()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "file-service: %v\n", err)
		return exitError
	}

	info := buildinfo.Get()
	logger := logging.New(stdout, logging.Options{Level: cfg.LogLevel, Service: info.Service})
	slog.SetDefault(logger)
	logger.Info("file-service starting",
		slog.String("version", info.Version),
		slog.String("commit", info.Commit),
		slog.Any("config", cfg),
	)

	ctx, stopJanitor := context.WithCancel(logging.WithLogger(ctx, logger))
	defer stopJanitor()

	// Opening the database is not tied to the stop signal: a start interrupted
	// half-way through a migration helps nobody. It is bounded instead.
	openCtx, cancelOpen := context.WithTimeout(context.WithoutCancel(ctx), startupTimeout)
	db, err := store.Open(openCtx, cfg.DBPath)
	cancelOpen()
	if err != nil {
		logger.Error("cannot open the database", slog.String("path", cfg.DBPath), logging.Err(err))
		return exitError
	}
	defer func() {
		if err := db.Close(); err != nil {
			logger.Warn("cannot close the database", logging.Err(err))
		}
	}()

	// The client is not connected here: MinIO may start after the service. The
	// readiness probe reports it.
	recorder := metrics.New(metrics.Build{Version: info.Version, GoVersion: info.GoVersion})
	minioStore, err := storage.NewMinIO(storage.MinIOConfig{
		Endpoint:  cfg.MinIO.Endpoint,
		AccessKey: cfg.MinIO.AccessKey.Reveal(),
		SecretKey: cfg.MinIO.SecretKey.Reveal(),
		Bucket:    cfg.MinIO.Bucket,
		UseTLS:    cfg.MinIO.UseTLS,
	})
	if err != nil {
		logger.Error("cannot configure the object storage", logging.Err(err))
		return exitError
	}
	objects := storage.WithErrorHook(minioStore, func(op storage.Op) { recorder.StorageError(string(op)) })

	service, err := files.New(files.Options{
		Repository:     db,
		Objects:        objects,
		Limits:         cfg.Limits(),
		PendingTimeout: cfg.Lifecycle.PendingTimeout,
	})
	if err != nil {
		logger.Error("cannot build the file service", logging.Err(err))
		return exitError
	}

	// Tokens: a missing or unreadable public key stops the service at once,
	// rather than answering 401 to every user later.
	publicKey, err := auth.LoadPublicKey(cfg.Auth.JWTPublicKeyPath)
	if err != nil {
		logger.Error("cannot load the JWT public key", logging.Err(err))
		return exitError
	}
	users, err := auth.NewUserVerifier(publicKey, nil)
	if err != nil {
		logger.Error("cannot use the JWT public key", logging.Err(err))
		return exitError
	}
	links, err := auth.NewLinkTokens([]byte(cfg.Auth.DownloadTokenSecret.Reveal()), cfg.Auth.DownloadLinkTTL, nil)
	if err != nil {
		logger.Error("cannot set up the download tokens", logging.Err(err))
		return exitError
	}

	handler := httpapi.NewHandler(httpapi.Options{
		Logger:  logger,
		Files:   service,
		Users:   users,
		Links:   links,
		Metrics: recorder,
		Ready: []httpapi.ReadyCheck{
			{Name: "sqlite", Check: db.Ping},
			{Name: "minio", Check: objects.Ping},
		},
		// From the stop signal on, the gateway must send nothing new here.
		Draining: func() bool { return ctx.Err() != nil },
	})
	var inFlight httpapi.InFlight
	srv := httpapi.NewServer(cfg.HTTPAddr, inFlight.Wrap(handler), logger)

	var lc net.ListenConfig
	ln, err := lc.Listen(context.WithoutCancel(ctx), "tcp", srv.Addr)
	if err != nil {
		logger.Error("cannot listen", slog.String("addr", srv.Addr), logging.Err(err))
		return exitError
	}
	logger.Info("http server listening", slog.String("addr", ln.Addr().String()))

	// The janitor of this replica (D15). It stops with the same signal as the
	// server; the database is closed only once both have returned.
	cleaner, err := janitor.New(janitor.Options{
		Repository:     db,
		Purger:         service,
		Retention:      cfg.Lifecycle.Retention,
		PendingTimeout: cfg.Lifecycle.PendingTimeout,
		Interval:       cfg.Lifecycle.JanitorInterval,
		Logger:         logger,
		OnRun:          func(r janitor.Report) { recordJanitorRun(recorder, r) },
	})
	if err != nil {
		logger.Error("cannot build the janitor", logging.Err(err))
		_ = ln.Close()
		return exitError
	}
	janitorDone := make(chan struct{})
	go func() {
		defer close(janitorDone)
		cleaner.Run(ctx)
	}()

	serveErr := httpapi.Serve(ctx, srv, ln, httpapi.ShutdownTimeout)
	stopJanitor() // also when the server failed without a signal
	<-janitorDone
	// When the grace period expired, the connections were cut but some
	// handlers are still releasing what they held: let them, before the
	// database is closed (deferred above).
	if !inFlight.Wait(handlerCleanupTimeout) {
		logger.Warn("some requests were still running when the service stopped")
	}
	if serveErr != nil {
		logger.Error("http server stopped with an error", logging.Err(serveErr))
		return exitError
	}
	logger.Info("file-service stopped")
	return exitOK
}

// recordJanitorRun turns the report of a janitor run into metrics.
func recordJanitorRun(m *metrics.Metrics, r janitor.Report) {
	m.FilesDeleted(string(domain.ReasonRetention), r.Expired)
	m.FilesDeleted(string(domain.ReasonAbandoned), r.Abandoned)
	switch {
	case r.Err != nil:
		m.JanitorRun(metrics.JanitorError)
	case r.PurgeFailed > 0:
		m.JanitorRun(metrics.JanitorPartial)
	default:
		m.JanitorRun(metrics.JanitorOK)
	}
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, `Usage: file-service [command]

Commands:
  run          start the HTTP server (default)
  healthcheck  probe /health/ready of the local server (Docker HEALTHCHECK)
  version      print version information
  help         show this help

Configuration comes from FS_* environment variables (see .env.example).
`)
}
