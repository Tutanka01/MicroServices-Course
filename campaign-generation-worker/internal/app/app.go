// Package app wires the worker together and runs it: task log, health and
// metrics server, task handlers (HTTP clients, LLM provider), RabbitMQ
// connection, topology check, publisher, one consumer per task queue, and the
// task log pruner. It is the only package that imports all the others.
package app

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"golang.org/x/sync/errgroup"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/buildinfo"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/client"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/config"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/llm"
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
	// abandonTimeout is how long abandoned tasks get to requeue their delivery
	// once the shutdown grace is over. GW_SHUTDOWN_GRACE + abandonTimeout must
	// stay below the stop_grace_period of the container (30 s + 3 s < 35 s).
	abandonTimeout = 3 * time.Second
	// taskLogRetention keeps task log entries 30 days (BR8).
	taskLogRetention = 30 * 24 * time.Hour
	// stalePackageAge is the age of a temporary ZIP file swept at startup:
	// far above the package deadline, so that the files of another worker
	// sharing the directory (dev runs on one host) are left alone.
	stalePackageAge = time.Hour
)

// The metrics observe the processing protocol and the internal HTTP calls.
var (
	_ task.Observer        = (*metrics.Metrics)(nil)
	_ client.Observer      = (*metrics.Metrics)(nil)
	_ task.PackageObserver = (*metrics.Metrics)(nil)
)

// Options holds what Run does not take from the configuration.
type Options struct {
	// Replica names this replica (logs, AMQP connection name).
	Replica string
	// Handlers replaces the task handlers (tests). Nil means the handlers
	// built from the configuration (newHandlers).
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
	handlers map[domain.TaskType]task.Handler
	taskLog  *store.TaskLog
	metrics  *metrics.Metrics
	conn     amqpConn
	topology messaging.TopologyWatch
	// consuming is true while both consumers of the current connection run.
	consuming atomic.Bool
	// pub publishes through the publisher of the current connection.
	pub publisher
	// tasks counts the deliveries in progress, across connections.
	tasks messaging.Tasks
}

// Run runs the worker until ctx is done (clean stop, nil error) or a
// component fails (error).
//
// The health and metrics server starts first and stops last, so that the
// probes answer while the worker connects and while it drains. RabbitMQ is
// dialled with backoff until it answers, and again after a connection loss
// (readiness 503 meanwhile).
func Run(ctx context.Context, cfg config.Config, logger *slog.Logger, opts Options) error {
	taskLog, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return err
	}
	defer func() { _ = taskLog.Close() }()

	w := &worker{cfg: cfg, logger: logger, opts: opts, taskLog: taskLog}
	if n, err := task.SweepTempPackages("", stalePackageAge, time.Now()); err != nil {
		logger.Warn("cannot sweep the temporary package files", logging.Err(err))
	} else if n > 0 {
		logger.Info("temporary package files of an earlier run removed", slog.Int("files", n))
	}
	info := buildinfo.Get()
	w.metrics = metrics.New(metrics.Build{Version: info.Version, GoVersion: info.GoVersion}, w.conn.connected)
	if w.handlers = opts.Handlers; w.handlers == nil {
		if w.handlers, err = newHandlers(cfg, logger, w.metrics); err != nil {
			return err
		}
	}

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
		w.consume(gctx)
		return nil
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

// consume processes the task queues until ctx is done, then stops (step 3.5):
//
//  1. the consumers are cancelled: no new delivery is taken, the prefetched
//     ones go back to the queue when their channel closes;
//  2. the tasks in progress, those of lost connections included, get
//     GW_SHUTDOWN_GRACE to finish normally;
//  3. after it, they are abandoned: their context is cancelled, so they nack
//     their delivery with requeue (never a task.failed) and RabbitMQ
//     redelivers it, to this worker or another replica;
//  4. a task still running abandonTimeout later is left behind: the
//     connection is closed (the broker requeues its delivery) and consume
//     returns.
func (w *worker) consume(ctx context.Context) {
	taskCtx, abandon := context.WithCancel(context.WithoutCancel(ctx))
	defer abandon()
	done := make(chan struct{})
	defer close(done)
	giveUp := make(chan struct{})
	go w.enforceGrace(ctx, done, abandon, giveUp)

	proc := task.NewProcessor(task.Config{
		Log:       w.taskLog,
		Publisher: &w.pub,
		Handlers:  w.handlers,
		Deadlines: map[domain.TaskType]time.Duration{
			domain.TaskTypeText:      w.cfg.TextTaskDeadline(),
			domain.TaskTypePackaging: w.cfg.Tasks.PackageDeadline,
		},
		Logger:   w.logger,
		Observer: w.metrics,
	})

	var pruner sync.WaitGroup
	pruner.Go(func() { w.taskLog.RunPruner(ctx, pruneInterval, taskLogRetention, w.logger) })
	w.supervise(ctx, taskCtx, proc)
	select {
	case <-w.tasks.Idle():
	case <-giveUp:
	}
	pruner.Wait()
}

// enforceGrace bounds the stop of consume (see consume): once ctx is done, it
// waits GW_SHUTDOWN_GRACE, then abandons the tasks still running, then, after
// abandonTimeout, closes the connection and closes giveUp. It returns as soon
// as done is closed.
func (w *worker) enforceGrace(ctx context.Context, done <-chan struct{}, abandon context.CancelFunc, giveUp chan<- struct{}) {
	select {
	case <-done:
		return
	case <-ctx.Done():
	}
	w.consuming.Store(false) // stopping: not ready any more
	w.logger.Info("stopping: waiting for the tasks in progress",
		slog.Int("tasks", w.tasks.Running()), slog.Duration("grace", w.cfg.ShutdownGrace))

	grace := time.NewTimer(w.cfg.ShutdownGrace)
	defer grace.Stop()
	select {
	case <-done:
		return
	case <-grace.C:
	}
	w.logger.Warn("shutdown grace over: tasks in progress abandoned and requeued",
		logging.Event("tasks_abandoned"), slog.Int("tasks", w.tasks.Running()))
	abandon()

	last := time.NewTimer(abandonTimeout)
	defer last.Stop()
	select {
	case <-done:
		return
	case <-last.C:
	}
	w.logger.Error("tasks did not stop after being abandoned: connection closed, RabbitMQ requeues their deliveries",
		slog.Int("tasks", w.tasks.Running()))
	w.conn.close()
	close(giveUp)
}

// supervise keeps a RabbitMQ session running until ctx is done: it connects
// (with backoff), runs a session, and when the session ends because the
// connection, a channel or a consumer was lost, it connects again, with a
// backoff from retryMinDelay to retryMaxDelay between sessions (reset after a
// session that lasted longer than retryMaxDelay).
func (w *worker) supervise(ctx, taskCtx context.Context, proc *task.Processor) {
	delay := retryMinDelay
	for reconnect := false; ; reconnect = true {
		conn, err := w.dial(ctx)
		if err != nil {
			return // ctx done
		}
		if reconnect {
			w.metrics.AMQPReconnected()
			w.logger.Info("rabbitmq reconnected", logging.Event("amqp_reconnected"))
		} else {
			w.logger.Info("rabbitmq connected", logging.Event("amqp_connected"))
		}

		start := time.Now()
		err = w.session(ctx, taskCtx, conn, proc)
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > retryMaxDelay {
			delay = retryMinDelay
		}
		w.logger.Warn("rabbitmq session lost, reconnecting", logging.Err(err), slog.Duration("retryIn", delay))
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		delay = min(2*delay, retryMaxDelay)
	}
}

// session uses conn until ctx is done (nil) or the broker ends it (error):
// it waits for the topology, opens the publisher, then consumes both task
// queues. The first consumer to fail stops the other one. On return the
// connection is closed and the worker reports itself not ready.
//
// taskCtx is the parent of the task contexts (see consume).
func (w *worker) session(ctx, taskCtx context.Context, conn *amqp.Connection, proc *task.Processor) error {
	w.conn.set(conn)
	defer func() {
		w.consuming.Store(false)
		w.topology.Reset()
		w.conn.set(nil)
		_ = conn.Close()
	}()

	if err := w.topology.WaitReady(ctx, conn, messaging.WorkerTopology, retryMinDelay, retryMaxDelay, w.logger); err != nil {
		return err
	}
	pub, err := messaging.NewPublisher(conn, w.cfg.AMQP.ConfirmTimeout, appID)
	if err != nil {
		return err
	}
	w.pub.set(pub)
	defer func() {
		w.pub.set(nil)
		_ = pub.Close()
	}()

	g, gctx := errgroup.WithContext(ctx)
	w.consuming.Store(true)
	for _, queue := range []string{messaging.QueueGeneration, messaging.QueuePackage} {
		g.Go(func() error {
			w.logger.Info("consuming", slog.String("queue", queue), slog.Int("prefetch", w.cfg.Concurrency))
			err := messaging.Consume(gctx, conn, messaging.ConsumerConfig{
				Queue:       queue,
				Prefetch:    w.cfg.Concurrency,
				Tag:         fmt.Sprintf("%s@%s/%s", appID, w.opts.Replica, queue),
				Tasks:       &w.tasks,
				TaskContext: taskCtx,
			}, func(ctx context.Context, d amqp.Delivery) {
				handleDelivery(ctx, proc, d, w.logger)
			})
			if err != nil {
				w.consuming.Store(false) // not ready while the other consumer stops
			}
			return err
		})
	}
	return g.Wait()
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

// handleDelivery runs the processing protocol on one delivery. The protocol
// never panics by design; if it does, the delivery is requeued.
func handleDelivery(ctx context.Context, proc *task.Processor, d amqp.Delivery, logger *slog.Logger) {
	defer func() {
		if r := recover(); r != nil {
			logger.Error("panic while processing a delivery, requeued", slog.Any("panic", r))
			_ = d.Nack(false, true)
		}
	}()
	var publishedAt time.Time
	if !d.Redelivered {
		publishedAt = d.Timestamp // zero when the publisher did not set it
	}
	proc.Process(ctx, task.Delivery{
		Body:        d.Body,
		Ack:         deliveryAck{d},
		Deferrals:   task.ParseDeferrals(d.Headers[task.HeaderDeferrals]),
		PublishedAt: publishedAt,
	})
}

// newHandlers builds the task handlers from the configuration.
//
// Text generation uses the HTTP clients of best-practices, auth-company and
// file-service, and the LLM provider of GW_LLM_PROVIDER behind the circuit
// breaker (D12) and llm.Generator (one call + at most one repair, each bounded
// by the scaled LLM timeout). Packaging uses the file-service client, and
// builds its ZIP in os.TempDir() (/tmp in the container).
//
// m receives the metrics of the HTTP calls, of the breaker and of the
// packages; nil means none.
func newHandlers(cfg config.Config, logger *slog.Logger, m *metrics.Metrics) (map[domain.TaskType]task.Handler, error) {
	provider, err := newProvider(cfg, logger)
	if err != nil {
		return nil, err
	}
	breakerCfg := llm.BreakerConfig{OpenDuration: cfg.BreakerOpenDuration(), Logger: logger}
	var httpObserver client.Observer // stays a nil interface without metrics
	var packageObserver task.PackageObserver
	if m != nil {
		httpObserver, packageObserver = m, m
		breakerCfg.OnStateChange = func(_, to llm.BreakerState) { m.BreakerStateChanged(to.String()) }
	}
	breaker := llm.NewBreaker(provider, breakerCfg)
	if m != nil {
		m.WatchBreaker(func() float64 { return float64(breaker.State()) })
	}

	opts := client.Options{
		ConnectTimeout:        cfg.HTTPClient.ConnectTimeout,
		ResponseHeaderTimeout: cfg.HTTPClient.ResponseHeaderTimeout,
		TransferTimeout:       cfg.HTTPClient.TransferTimeout,
		Observer:              httpObserver,
	}
	guidelines, err := client.NewBestPractices(cfg.Services.BestPracticesURL, opts)
	if err != nil {
		return nil, err
	}
	profiles, err := client.NewAuthCompany(cfg.Services.AuthCompanyURL, opts)
	if err != nil {
		return nil, err
	}
	files, err := client.NewFileService(cfg.Services.FileServiceURL, opts)
	if err != nil {
		return nil, err
	}

	return map[domain.TaskType]task.Handler{
		domain.TaskTypeText: task.TextHandler{
			Profiles:   profiles,
			Guidelines: guidelines,
			LLM:        llm.Generator{Provider: breaker, CallTimeout: cfg.LLMTimeout()},
			Files:      fileStore{files},
		},
		domain.TaskTypePackaging: task.PackageHandler{
			Files:    fileStore{files},
			Source:   fileStore{files},
			Observer: packageObserver,
		},
	}, nil
}

// newProvider returns the LLM provider of GW_LLM_PROVIDER.
func newProvider(cfg config.Config, logger *slog.Logger) (llm.Provider, error) {
	switch cfg.LLM.Provider {
	case config.ProviderSimulated:
		return llm.NewSimulator(cfg.LLM.SimControlFile, llm.WithSimLogger(logger)), nil
	case config.ProviderOpenAI:
		return llm.NewOpenAI(llm.OpenAIConfig{
			APIKey:         cfg.OpenAI.APIKey.Reveal(),
			Model:          cfg.OpenAI.Model,
			Temperature:    cfg.OpenAI.Temperature,
			RequestTimeout: cfg.LLMTimeout(),
		})
	default:
		return nil, fmt.Errorf("unknown GW_LLM_PROVIDER %q", cfg.LLM.Provider)
	}
}
