// Command file-service is the Brightfield File Service.
//
// It is the only component that touches the object storage (SAD ADR-06): it stores
// briefs, generated assets, packages and logos per company, streams them back to
// internal services, and serves personal, short-lived downloads to users.
//
// Usage:
//
//	file-service [run]     load the configuration (FS_* variables) and serve HTTP
//	                       until SIGINT or SIGTERM (default command)
//	file-service version   print version information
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

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/buildinfo"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/config"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/httpapi"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/observability/logging"
)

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

	handler := httpapi.NewHandler(httpapi.Options{Logger: logger})
	srv := httpapi.NewServer(cfg.HTTPAddr, handler, logger)

	var lc net.ListenConfig
	ln, err := lc.Listen(context.WithoutCancel(ctx), "tcp", srv.Addr)
	if err != nil {
		logger.Error("cannot listen", slog.String("addr", srv.Addr), logging.Err(err))
		return exitError
	}
	logger.Info("http server listening", slog.String("addr", ln.Addr().String()))

	ctx = logging.WithLogger(ctx, logger)
	if err := httpapi.Serve(ctx, srv, ln, httpapi.ShutdownTimeout); err != nil {
		logger.Error("http server stopped with an error", logging.Err(err))
		return exitError
	}
	logger.Info("file-service stopped")
	return exitOK
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, `Usage: file-service [command]

Commands:
  run        start the HTTP server (default)
  version    print version information
  help       show this help

Configuration comes from FS_* environment variables (see .env.example).
`)
}
