// Package app wires the worker together and runs it: task log, health and
// metrics server, RabbitMQ connection, topology check, publisher, one consumer
// per task queue, and the task log pruner. It is the only package that imports
// all the others.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"golang.org/x/sync/errgroup"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/buildinfo"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/config"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/messaging"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/observability/logging"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/observability/metrics"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/store"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/task"
)

// Lifecycle settings that are not configuration.
const (
	appID              = "generation-worker"
	amqpConnectTimeout = 10 * time.Second
	// Backoff between connection attempts and between topology checks.
	retryMinDelay = time.Second
	retryMaxDelay = 30 * time.Second
	pruneInterval = time.Hour
	// taskLogRetention keeps task log entries 30 days (BR8).
	taskLogRetention = 30 * 24 * time.Hour
)

// The metrics are the task observer of the processing protocol.
var _ task.Observer = (*metrics.Metrics)(nil)

// Options holds what Run does not take from the configuration.
type Options struct {
	// Replica names this replica (logs, AMQP connection name).
	Replica string
	// Handlers replaces the task handlers (tests). Nil means DefaultHandlers.
	Handlers map[domain.TaskType]task.Handler
	// Listener replaces the listener of the health and metrics server (tests).
	// Nil means listening on cfg.HTTPAddr.
	Listener net.Listener
}

// worker holds what the components of one Run share.
type worker struct {
	cfg      config.Config
	logger   *slog.Logger
	opts     Options
	taskLog  *store.TaskLog
	metrics  *metrics.Metrics
	conn     amqpConn
	topology messaging.TopologyWatch
}

// Run runs the worker until ctx is done (clean stop, nil error) or a
// component fails (error).
//
// The health and metrics server starts first and stops last, so that the
// probes answer while the worker connects and while it drains. RabbitMQ is
// dialled with backoff until it answers (readiness 503 meanwhile). Once
// connected, a broker failure stops the worker: the container restarts it
// (the reconnect supervisor comes with step 3.4).
func Run(ctx context.Context, cfg config.Config, logger *slog.Logger, opts Options) error {
	taskLog, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return err
	}
	defer func() { _ = taskLog.Close() }()

	w := &worker{cfg: cfg, logger: logger, opts: opts, taskLog: taskLog}
	info := buildinfo.Get()
	w.metrics = metrics.New(metrics.Build{Version: info.Version, GoVersion: info.GoVersion}, w.conn.connected)

	ln := opts.Listener
	if ln == nil {
		if ln, err = listen(ctx, cfg.HTTPAddr); err != nil {
			return err
		}
	}
	logger.Info("http server listening", slog.String("addr", ln.Addr().String()))

	g, gctx := errgroup.WithContext(ctx)
	consumersDone := make(chan struct{})
	g.Go(func() error {
		defer close(consumersDone)
		return w.consume(gctx)
	})
	g.Go(func() error {
		return serveHTTP(ln, newHTTPHandler(w.metrics, w.readinessCheckers(), logger), consumersDone)
	})
	if err := g.Wait(); err != nil && ctx.Err() == nil {
		return err
	}
	logger.Info("worker stopped")
	return nil
}

// consume connects to RabbitMQ, waits for the topology, then consumes both
// task queues until ctx is done (nil) or a consumer fails (error).
func (w *worker) consume(ctx context.Context) error {
	conn, err := w.dial(ctx)
	if err != nil {
		return stoppedIsNil(err)
	}
	defer func() { _ = conn.Close() }()
	w.conn.set(conn)
	w.logger.Info("rabbitmq connected", logging.Event("amqp_connected"))

	if err := w.topology.WaitReady(ctx, conn, messaging.WorkerTopology, retryMinDelay, retryMaxDelay, w.logger); err != nil {
		return stoppedIsNil(err)
	}

	pub, err := messaging.NewPublisher(conn, w.cfg.AMQP.ConfirmTimeout, appID)
	if err != nil {
		return err
	}
	defer func() { _ = pub.Close() }()

	handlers := w.opts.Handlers
	if handlers == nil {
		handlers = DefaultHandlers()
	}
	proc := task.NewProcessor(task.Config{
		Log:       w.taskLog,
		Publisher: publisher{pub},
		Handlers:  handlers,
		Deadlines: map[domain.TaskType]time.Duration{
			domain.TaskTypeText:      w.cfg.TextTaskDeadline(),
			domain.TaskTypePackaging: w.cfg.Tasks.PackageDeadline,
		},
		Logger:   w.logger,
		Observer: w.metrics,
	})

	g, gctx := errgroup.WithContext(ctx)
	for _, queue := range []string{messaging.QueueGeneration, messaging.QueuePackage} {
		g.Go(func() error {
			w.logger.Info("consuming", slog.String("queue", queue), slog.Int("prefetch", w.cfg.Concurrency))
			return messaging.Consume(gctx, conn, messaging.ConsumerConfig{
				Queue:    queue,
				Prefetch: w.cfg.Concurrency,
				Tag:      fmt.Sprintf("%s@%s/%s", appID, w.opts.Replica, queue),
			}, func(taskCtx context.Context, d amqp.Delivery) {
				handleDelivery(taskCtx, proc, d, w.logger)
			})
		})
	}
	g.Go(func() error {
		w.taskLog.RunPruner(gctx, pruneInterval, taskLogRetention, w.logger)
		return nil
	})

	if err := g.Wait(); err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}

// dial connects to RabbitMQ, with backoff between attempts, until it
// succeeds or ctx is done. Each failure is logged (the error never holds the
// password).
func (w *worker) dial(ctx context.Context) (*amqp.Connection, error) {
	delay := retryMinDelay
	for {
		conn, err := messaging.Dial(ctx, messaging.DialConfig{
			URL:            w.cfg.AMQP.URL(),
			Heartbeat:      w.cfg.AMQP.Heartbeat,
			ConnectTimeout: amqpConnectTimeout,
			Name:           appID + "@" + w.opts.Replica,
		})
		if err == nil {
			return conn, nil
		}
		w.logger.Warn("rabbitmq unreachable, retrying", logging.Err(err), slog.Duration("retryIn", delay))
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
		delay = min(2*delay, retryMaxDelay)
	}
}

// stoppedIsNil turns a cancellation (stop requested while waiting) into a clean stop.
func stoppedIsNil(err error) error {
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// handleDelivery runs the processing protocol on one delivery. The protocol
// never panics by design; if it does, the delivery is requeued.
func handleDelivery(ctx context.Context, proc *task.Processor, d amqp.Delivery, logger *slog.Logger) {
	defer func() {
		if r := recover(); r != nil {
			logger.Error("panic while processing a delivery, requeued", slog.Any("panic", r))
			_ = d.Nack(false, true)
		}
	}()
	proc.Process(ctx, task.Delivery{
		Body:      d.Body,
		Ack:       deliveryAck{d},
		Deferrals: task.ParseDeferrals(d.Headers[task.HeaderDeferrals]),
	})
}

// errNotImplemented ends tasks whose handler does not exist yet.
var errNotImplemented = errors.New("not implemented yet")

// DefaultHandlers are the handlers of the walking skeleton: they decode and
// validate the task, then fail it with a non-retryable INTERNAL_ERROR, because
// text generation (step 2.5) and packaging (step 4.3) are not wired yet. A
// fake success would make the campaign manager believe a file exists.
func DefaultHandlers() map[domain.TaskType]task.Handler {
	notImplemented := func(what string) *domain.TaskError {
		te := domain.NewError(domain.CodeInternalError, fmt.Errorf("%s: %w", what, errNotImplemented))
		te.Retryable = false
		return te
	}
	return map[domain.TaskType]task.Handler{
		domain.TaskTypeText: task.HandlerFunc(func(_ context.Context, body []byte) ([]domain.ResultAsset, error) {
			if _, err := domain.DecodeTextTask(body); err != nil {
				return nil, err
			}
			return nil, notImplemented("text generation")
		}),
		domain.TaskTypePackaging: task.HandlerFunc(func(_ context.Context, body []byte) ([]domain.ResultAsset, error) {
			if _, err := domain.DecodePackageTask(body); err != nil {
				return nil, err
			}
			return nil, notImplemented("packaging")
		}),
	}
}
