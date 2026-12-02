package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/observability/logging"
)

// Server settings (plan §7).
const (
	ReadHeaderTimeout = 5 * time.Second
	IdleTimeout       = 60 * time.Second
	MaxHeaderBytes    = 16 << 10 // 16 KiB
	// ShutdownTimeout is how long Serve waits for in-flight transfers on SIGTERM.
	ShutdownTimeout = 25 * time.Second
)

// NewServer returns an HTTP server with the settings of plan §7.
//
// There is no global ReadTimeout or WriteTimeout: uploads and downloads are
// long streams, so each handler sets its own deadline with
// http.ResponseController (upload read 60 s, download write 10 min).
func NewServer(addr string, h http.Handler, logger *slog.Logger) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: ReadHeaderTimeout,
		IdleTimeout:       IdleTimeout,
		MaxHeaderBytes:    MaxHeaderBytes,
		// Errors of net/http itself (bad TLS handshake, accept errors) go to the JSON logs.
		ErrorLog: slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}
}

// Serve serves srv on ln until ctx is cancelled, then shuts down gracefully:
// it stops accepting connections and waits up to grace for in-flight requests.
// It returns nil after a clean shutdown. It logs with the logger of ctx.
func Serve(ctx context.Context, srv *http.Server, ln net.Listener, grace time.Duration) error {
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()

	select {
	case err := <-served:
		// Serve only returns before Shutdown on a real failure.
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
	}

	logging.FromContext(ctx).Info("http server shutting down", slog.String("grace", grace.String()))
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), grace)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		_ = srv.Close() // grace period over: cut the remaining connections
		return fmt.Errorf("http server shutdown: %w", err)
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("http server: %w", err)
	}
	return nil
}
