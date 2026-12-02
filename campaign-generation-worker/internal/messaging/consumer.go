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
}

// Consume consumes cfg.Queue on its own channel and calls handle for each
// delivery, each in its own goroutine. handle must settle the delivery (ack or
// nack); it gets a context that is NOT cancelled when ctx is, so that a
// shutdown never cuts a task in the middle.
//
// When ctx is done, Consume cancels the consumer, waits for the deliveries in
// progress, closes the channel (the broker requeues the deliveries prefetched
// but not handled) and returns nil. If the broker ends the consumer first, it
// waits the same way and returns an error wrapping ErrConsumerStopped.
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

	taskCtx := context.WithoutCancel(ctx)
	var inFlight sync.WaitGroup
	// Runs before the deferred ch.Close: handlers need the channel to settle.
	defer inFlight.Wait()

	for {
		select {
		case <-ctx.Done():
			_ = ch.Cancel(cfg.Tag, false)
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
			inFlight.Go(func() { handle(taskCtx, d) })
		}
	}
}
