package messaging

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// Topology lists what the worker needs to find on the broker.
type Topology struct {
	Queues    []string
	Exchanges []Exchange
}

// Exchange is an exchange the worker publishes to.
type Exchange struct {
	Name string
	Kind string // "headers", "fanout"…
}

// WorkerTopology is what the generation worker uses: it consumes the task
// queues, publishes results, and publishes retry copies. The kinds are those of
// the shared definitions. A passive declare only checks that the name exists
// (AMQP 0-9-1 ignores the other fields), so the kind documents what we expect.
var WorkerTopology = Topology{
	Queues: []string{QueueGeneration, QueuePackage, QueueResults},
	Exchanges: []Exchange{
		{Name: ExchangeRetry, Kind: amqp.ExchangeHeaders},
		{Name: ExchangeResults, Kind: amqp.ExchangeFanout},
	},
}

// CheckTopology checks with passive declares that every queue and exchange of
// t exists. Each check uses its own channel, because a missing object makes
// the broker close the channel. The error lists every missing object.
func CheckTopology(conn *amqp.Connection, t Topology) error {
	var errs []error
	check := func(what string, declare func(ch *amqp.Channel) error) {
		ch, err := conn.Channel()
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: open channel: %w", what, err))
			return
		}
		if err := declare(ch); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", what, err))
		}
		_ = ch.Close() // already closed by the broker after a failure
	}
	for _, q := range t.Queues {
		check("queue "+q, func(ch *amqp.Channel) error {
			_, err := ch.QueueDeclarePassive(q, true, false, false, false, nil)
			return err
		})
	}
	for _, x := range t.Exchanges {
		check("exchange "+x.Name, func(ch *amqp.Channel) error {
			return ch.ExchangeDeclarePassive(x.Name, x.Kind, true, false, false, false, nil)
		})
	}
	return errors.Join(errs...)
}

// TopologyWatch checks the topology until it is complete and records the
// result for the readiness probe.
type TopologyWatch struct {
	ok atomic.Bool
}

// OK reports whether the last check found the whole topology.
func (w *TopologyWatch) OK() bool { return w.ok.Load() }

// Reset forgets the last check (connection lost): OK is false until the next
// WaitReady succeeds.
func (w *TopologyWatch) Reset() { w.ok.Store(false) }

// WaitReady checks the topology, with backoff from minDelay to maxDelay
// between checks, until it is complete, ctx is done, or conn is closed (an
// error wrapping amqp.ErrClosed). Each failure is logged.
func (w *TopologyWatch) WaitReady(ctx context.Context, conn *amqp.Connection, t Topology,
	minDelay, maxDelay time.Duration, logger *slog.Logger,
) error {
	delay := minDelay
	for {
		if conn.IsClosed() {
			w.ok.Store(false)
			return fmt.Errorf("check topology: %w", amqp.ErrClosed)
		}
		err := CheckTopology(conn, t)
		w.ok.Store(err == nil)
		if err == nil {
			logger.Info("rabbitmq topology found")
			return nil
		}
		logger.Warn("rabbitmq topology incomplete, retrying",
			slog.String("error", err.Error()), slog.Duration("retryIn", delay))
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		delay = min(2*delay, maxDelay)
	}
}
