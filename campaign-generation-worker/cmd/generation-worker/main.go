// Command generation-worker is the Brightfield campaign generation worker.
//
// It consumes text-generation and packaging tasks from RabbitMQ, generates
// marketing text assets with an LLM, assembles campaign packages, and reports
// outcomes to the campaign manager.
//
// Usage:
//
//	generation-worker run       load the configuration and run the worker until
//	                            SIGINT or SIGTERM (walking skeleton: text and
//	                            packaging tasks fail as not implemented yet)
//	generation-worker healthcheck
//	                            probe the local /health/live (GW_HTTP_ADDR);
//	                            exit 0 on 200, else 1 (Docker HEALTHCHECK: the
//	                            distroless image has no curl)
//	generation-worker version   print version information
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/app"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/buildinfo"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/config"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/observability/logging"
)

const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run dispatches the sub-command and returns the process exit code.
// It is separated from main so that it can be tested without exiting.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return exitUsage
	}

	switch args[0] {
	case "version", "--version", "-v":
		_, _ = fmt.Fprintln(stdout, buildinfo.Get())
		return exitOK
	case "help", "--help", "-h":
		printUsage(stdout)
		return exitOK
	case "run":
		return runWorker(stdout, stderr)
	case "healthcheck":
		return healthcheck(os.Getenv("GW_HTTP_ADDR"), stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "unknown command %q\n\n", args[0])
		printUsage(stderr)
		return exitUsage
	}
}

// runWorker loads the configuration and runs the worker until SIGINT or
// SIGTERM. Logs go to stdout as JSON; configuration errors go to stderr as
// plain text, before any logger exists.
func runWorker(stdout, stderr io.Writer) int {
	cfg, err := config.Load()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return exitError
	}

	info := buildinfo.Get()
	replica := replicaName()
	logger := logging.New(stdout, logging.Options{
		Level:   cfg.LogLevel,
		Service: info.Service,
		Replica: replica,
		Version: info.Version,
	})
	slog.SetDefault(logger)
	logger.Info("worker starting", slog.String("commit", info.Commit), slog.Any("config", cfg))

	// The first signal starts the graceful stop (bounded by GW_SHUTDOWN_GRACE);
	// once it is caught, the default behaviour comes back, so a second signal
	// ends the process at once.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop)
	if err := app.Run(ctx, cfg, logger, app.Options{Replica: replica}); err != nil {
		logger.Error("worker failed", logging.Err(err))
		return exitError
	}
	return exitOK
}

// replicaName identifies this replica in logs: the container hostname.
func replicaName() string {
	name, err := os.Hostname()
	if err != nil || name == "" {
		return "unknown"
	}
	return name
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, `Usage: generation-worker <command>

Commands:
  run          start the worker
  healthcheck  probe the local liveness endpoint (exit 0 when healthy)
  version      print version information
  help         show this help
`)
}
