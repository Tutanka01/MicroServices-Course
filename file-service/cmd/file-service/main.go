// Command file-service is the Brightfield File Service.
//
// It is the only component that touches the object storage (SAD ADR-06): it stores
// briefs, generated assets, packages and logos per company, streams them back to
// internal services, and serves personal, short-lived downloads to users.
//
// Usage:
//
//	file-service run       start the HTTP server (not implemented yet)
//	file-service version   print version information
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/buildinfo"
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
		_, _ = fmt.Fprintln(stderr, "the HTTP server is not implemented yet")
		return exitError
	default:
		_, _ = fmt.Fprintf(stderr, "unknown command %q\n\n", args[0])
		printUsage(stderr)
		return exitUsage
	}
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, `Usage: file-service <command>

Commands:
  run        start the HTTP server
  version    print version information
  help       show this help
`)
}
