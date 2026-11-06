// Command generation-worker is the Brightfield campaign generation worker.
//
// It consumes text-generation and packaging tasks from RabbitMQ, generates
// marketing text assets with an LLM, assembles campaign packages, and reports
// outcomes to the campaign manager.
//
// Usage:
//
//	generation-worker run       start the worker (not implemented yet)
//	generation-worker version   print version information
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/buildinfo"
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
		_, _ = fmt.Fprintln(stderr, "run: not implemented yet")
		return exitError
	default:
		_, _ = fmt.Fprintf(stderr, "unknown command %q\n\n", args[0])
		printUsage(stderr)
		return exitUsage
	}
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, `Usage: generation-worker <command>

Commands:
  run        start the worker
  version    print version information
  help       show this help
`)
}
