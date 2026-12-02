// Package app wires the worker together and runs it: task log, RabbitMQ
// connection, topology check, publisher, one consumer per task queue, and the
// task log pruner. It is the only package that imports all the others.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"golang.org/x/sync/errgroup"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/config"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/messaging"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/observability/logging"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/store"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/task"
)

// Lifecycle settings that are not configuration.
const (
	appID              = "generation-worker"
	amqpConnectTimeout = 10 * time.Second
	topologyMinDelay   = time.Second
	topologyMaxDelay   = 30 * time.Second
	pruneInterval      = time.Hour
	// taskLogRetention keeps task log entries 30 days (BR8).
	taskLogRetention = 30 * 24 * time.Hour
)

// Options holds what Run does not take from the configuration.
type Options struct {
	// Replica names this replica (logs, AMQP connection name).
	Replica string
	// Handlers replaces the task handlers (tests). Nil means DefaultHandlers.
	Handlers map[domain.TaskType]task.Handler
}

// Run runs the worker until ctx is done (clean stop, nil error) or a
// component fails (error). On a broker failure the worker stops: the container
// restarts it (the reconnect supervisor comes with step 3.4).
func Run(ctx context.Context, cfg config.Config, logger *slog.Logger, opts Options) error {
	taskLog, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return err
	}
	defer func() { _ = taskLog.Close() }()

	conn, err := messaging.Dial(ctx, messaging.DialConfig{
		URL:            cfg.AMQP.URL(),
		Heartbeat:      cfg.AMQP.Heartbeat,
		ConnectTimeout: amqpConnectTimeout,
		Name:           appID + "@" + opts.Replica,
	})
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	logger.Info("rabbitmq connected", logging.Event("amqp_connected"))

	var topology messaging.TopologyWatch
	if err := topology.WaitReady(ctx, conn, messaging.WorkerTopology, topologyMinDelay, topologyMaxDelay, logger); err != nil {
		if errors.Is(err, context.Canceled) {
			return nil // stopped while waiting
		}
		return err
	}

	pub, err := messaging.NewPublisher(conn, cfg.AMQP.ConfirmTimeout, appID)
	if err != nil {
		return err
	}
	defer func() { _ = pub.Close() }()

	handlers := opts.Handlers
	if handlers == nil {
		handlers = DefaultHandlers()
	}
	proc := task.NewProcessor(task.Config{
		Log:       taskLog,
		Publisher: publisher{pub},
		Handlers:  handlers,
		Deadlines: map[domain.TaskType]time.Duration{
			domain.TaskTypeText:      cfg.TextTaskDeadline(),
			domain.TaskTypePackaging: cfg.Tasks.PackageDeadline,
		},
		Logger: logger,
	})

	g, gctx := errgroup.WithContext(ctx)
	for _, queue := range []string{messaging.QueueGeneration, messaging.QueuePackage} {
		g.Go(func() error {
			logger.Info("consuming", slog.String("queue", queue), slog.Int("prefetch", cfg.Concurrency))
			return messaging.Consume(gctx, conn, messaging.ConsumerConfig{
				Queue:    queue,
				Prefetch: cfg.Concurrency,
				Tag:      fmt.Sprintf("%s@%s/%s", appID, opts.Replica, queue),
			}, func(taskCtx context.Context, d amqp.Delivery) {
				handleDelivery(taskCtx, proc, d, logger)
			})
		})
	}
	g.Go(func() error {
		taskLog.RunPruner(gctx, pruneInterval, taskLogRetention, logger)
		return nil
	})

	err = g.Wait()
	if err != nil && ctx.Err() == nil {
		return err
	}
	logger.Info("worker stopped")
	return nil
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
	proc.Process(ctx, task.Delivery{Body: d.Body, Ack: deliveryAck{d}})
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
