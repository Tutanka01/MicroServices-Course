// Command devstubs serves stand-ins for best-practices, auth-company and
// file-service on one port (dev tool; see internal/devstubs). Point the three
// GW_*_URL variables of the worker at it.
//
// Usage:
//
//	go run ./cmd/devstubs -addr 127.0.0.1:8090
//	curl -s localhost:8090/dev/files          # files stored so far
//	curl -s 'localhost:8090/internal/v1/files/<fileId>/content?companyId=company_001'
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/devstubs"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("devstubs", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", "127.0.0.1:8090", "listen address")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	logger := slog.New(slog.NewJSONHandler(stdout, nil)).With(slog.String("service", "devstubs"))

	stub, err := devstubs.New(logger)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	srv := &http.Server{
		Addr:              *addr,
		Handler:           stub,
		ReadHeaderTimeout: 5 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	logger.Info("listening", slog.String("addr", *addr))

	select {
	case err := <-errc:
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
