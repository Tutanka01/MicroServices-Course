package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/observability/health"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/observability/metrics"
)

// Settings of the health and metrics server.
const (
	metricsPath = "/metrics"
	// readinessTimeout bounds all readiness checks of one probe.
	readinessTimeout      = 2 * time.Second
	httpReadHeaderTimeout = 5 * time.Second
	httpIdleTimeout       = 60 * time.Second
	httpShutdownTimeout   = 5 * time.Second
)

// Readiness check failures (logged at debug level, never sent to the client).
var (
	errAMQPDisconnected   = errors.New("rabbitmq connection closed")
	errTopologyIncomplete = errors.New("rabbitmq topology not found yet")
	errNotConsuming       = errors.New("task queues not consumed")
)

// amqpConn holds the current RabbitMQ connection, for the probes and metrics.
type amqpConn struct {
	p atomic.Pointer[amqp.Connection]
}

func (c *amqpConn) set(conn *amqp.Connection) { c.p.Store(conn) }

// close closes the current connection, if any.
func (c *amqpConn) close() {
	if conn := c.p.Load(); conn != nil {
		_ = conn.Close()
	}
}

// connected reports whether a connection exists and is open.
func (c *amqpConn) connected() bool {
	conn := c.p.Load()
	return conn != nil && !conn.IsClosed()
}

// readinessCheckers are the checks of /health/ready: the task log takes the
// write lock, the RabbitMQ connection is open, the topology was found, both
// task queues are consumed.
func (w *worker) readinessCheckers() []health.Checker {
	return []health.Checker{
		{Name: "sqlite", Check: w.taskLog.Ping},
		{Name: "amqp", Check: func(context.Context) error {
			if !w.conn.connected() {
				return errAMQPDisconnected
			}
			return nil
		}},
		{Name: "topology", Check: func(context.Context) error {
			if !w.topology.OK() {
				return errTopologyIncomplete
			}
			return nil
		}},
		{Name: "consumers", Check: func(context.Context) error {
			if !w.consuming.Load() {
				return errNotConsuming
			}
			return nil
		}},
	}
}

// newHTTPHandler routes the probes and the metrics.
func newHTTPHandler(m *metrics.Metrics, checkers []health.Checker, logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	health.Register(mux, checkers, readinessTimeout, logger)
	mux.Handle("GET "+metricsPath, m.Handler())
	return mux
}

// listen opens the listener of the health and metrics server. A taken port
// fails the startup at once.
func listen(ctx context.Context, addr string) (net.Listener, error) {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("http server: %w", err)
	}
	return ln, nil
}

// serveHTTP serves h on ln until stop is closed, then shuts the server down
// gracefully. It returns an error only if the server fails on its own.
func serveHTTP(ln net.Listener, h http.Handler, stop <-chan struct{}) error {
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: httpReadHeaderTimeout,
		IdleTimeout:       httpIdleTimeout,
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()

	select {
	case err := <-served:
		return fmt.Errorf("http server: %w", err)
	case <-stop:
	}
	ctx, cancel := context.WithTimeout(context.Background(), httpShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		return fmt.Errorf("http server shutdown: %w", err)
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("http server: %w", err)
	}
	return nil
}
