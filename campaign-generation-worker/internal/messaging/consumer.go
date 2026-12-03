package messaging

import (
	"context"
	"errors"
	"fmt"
	"sync"

	amqp "github.com/rabbitmq/amqp091-go"
)

// ErrConsumerStopped means the broker or the connection ended the consumer
// (channel or connection closed, consumer cancelled by the broker).
var ErrConsumerStopped = errors.New("consumer stopped by the broker")

// ConsumerConfig configures one consumer.
type ConsumerConfig struct {
	Queue string
	// Prefetch is the most unacknowledged deliveries at a time (GW_CONCURRENCY);
	// it is also the most deliveries handled at the same time.
	Prefetch int
	// Tag names the consumer in the management UI.
	Tag string
	// Tasks tracks the deliveries in progress. Several consumers, and the
	// consumers of successive connections, may share it, so that their owner can
	// wait for every task before it stops. Nil means a tracker of this call only.
	Tasks *Tasks
	// TaskContext is the parent of the context given to handle. Its owner
	// cancels it to abandon the tasks (shutdown grace over). Nil means a
	// context that is never cancelled.
	TaskContext context.Context
}

// Tasks counts tasks running in their own goroutines. Unlike sync.WaitGroup,
// a task may start while another goroutine waits: two consumers share one
// Tasks, and one may stop while the other still receives deliveries. The
// zero value is ready to use.
type Tasks struct {
	mu   sync.Mutex
	n    int
	idle chan struct{} // closed when n drops to 0; nil while n is 0
}

// closedChan is the Idle channel when no task runs.
var closedChan = func() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}()

// Go runs f in a new goroutine, counted until it returns.
func (t *Tasks) Go(f func()) {
	t.mu.Lock()
	if t.n == 0 {
		t.idle = make(chan struct{})
	}
	t.n++
	t.mu.Unlock()
	go func() {
		defer t.done()
		f()
	}()
}

func (t *Tasks) done() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.n--
	if t.n == 0 {
		close(t.idle)
		t.idle = nil
	}
}

// Idle returns a channel closed once no task runs (at once if none runs now).
func (t *Tasks) Idle() <-chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.n == 0 {
		return closedChan
	}
	return t.idle
}

// Running returns how many tasks run now.
func (t *Tasks) Running() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.n
}

// Wait waits until no task runs.
func (t *Tasks) Wait() { <-t.Idle() }

// Consume consumes cfg.Queue on its own channel and calls handle for each
// delivery, each in its own goroutine counted in cfg.Tasks. handle must settle
// the delivery (ack or nack); it gets cfg.TaskContext, NOT ctx, so that
// stopping the consumer never cuts a task in the middle.
//
// When ctx is done, Consume cancels the consumer, waits for every task of
// cfg.Tasks (or until the broker closes the channel), closes the channel (the
// broker requeues the deliveries prefetched but not handled) and returns nil.
//
// If the broker ends the consumer first, Consume returns at once an error
// wrapping ErrConsumerStopped, without waiting for the tasks: the channel is
// gone, their acks will fail and the broker redelivers them, so waiting would
// only delay the reconnection. They go on in their goroutines; the owner of
// cfg.Tasks waits for them.
func Consume(ctx context.Context, conn *amqp.Connection, cfg ConsumerConfig,
	handle func(ctx context.Context, d amqp.Delivery),
) error {
	ch, err := conn.Channel()
	if err != nil {
		return fmt.Errorf("consume %s: open channel: %w", cfg.Queue, err)
	}
	defer func() { _ = ch.Close() }()

	if err := ch.Qos(cfg.Prefetch, 0, false); err != nil {
		return fmt.Errorf("consume %s: set prefetch: %w", cfg.Queue, err)
	}
	closed := ch.NotifyClose(make(chan *amqp.Error, 1))
	deliveries, err := ch.Consume(cfg.Queue, cfg.Tag, false, false, false, false, nil)
	if err != nil {
		return fmt.Errorf("consume %s: %w", cfg.Queue, err)
	}

	tasks := cfg.Tasks
	if tasks == nil {
		tasks = &Tasks{}
	}
	taskCtx := cfg.TaskContext
	if taskCtx == nil {
		taskCtx = context.WithoutCancel(ctx)
	}
	for {
		select {
		case <-ctx.Done():
			_ = ch.Cancel(cfg.Tag, false)
			// Before the deferred ch.Close: the tasks need the channel to
			// settle. Unless it is gone (connection lost while stopping, e.g.
			// the other consumer failed): then they can no longer settle on it.
			select {
			case <-tasks.Idle():
			case <-closed: //nolint:errcheck // the close reason does not matter here
			}
			return nil
		case d, ok := <-deliveries:
			if !ok {
				reason := "consumer cancelled"
				select {
				case e := <-closed:
					if e != nil {
						reason = e.Error()
					}
				default:
				}
				return fmt.Errorf("consume %s: %w: %s", cfg.Queue, ErrConsumerStopped, reason)
			}
			tasks.Go(func() { handle(taskCtx, d) })
		}
	}
}
