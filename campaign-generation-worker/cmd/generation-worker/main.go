// Command generation-worker is the Brightfield campaign generation worker.
//
// It consumes text-generation and packaging tasks from RabbitMQ, generates
// marketing text assets with an LLM, assembles campaign packages, and reports
// outcomes to the campaign manager.
//
// Usage:
//
//	generation-worker run       load the configuration and start the worker
//	                            (the processing loop is not implemented yet)
//	generation-worker version   print version information
package main

import (
	"fmt"
	"io"
	"log/slog"
	"os"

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
	default:
		_, _ = fmt.Fprintf(stderr, "unknown command %q\n\n", args[0])
		printUsage(stderr)
		return exitUsage
	}
}

// runWorker loads the configuration and starts the worker. Logs go to stdout as
// JSON; configuration errors go to stderr as plain text, before any logger exists.
func runWorker(stdout, stderr io.Writer) int {
	cfg, err := config.Load()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return exitError
	}

	info := buildinfo.Get()
	logger := logging.New(stdout, logging.Options{
		Level:   cfg.LogLevel,
		Service: info.Service,
		Replica: replicaName(),
		Version: info.Version,
	})
	slog.SetDefault(logger)

	logger.Info("worker starting", slog.String("commit", info.Commit), slog.Any("config", cfg))
	logger.Error("processing loop not implemented yet")
	return exitError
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
  run        start the worker
  version    print version information
  help       show this help
`)
}
