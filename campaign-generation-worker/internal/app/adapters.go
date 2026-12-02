package app

import (
	"context"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/messaging"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/task"
)

// deliveryAck settles one AMQP delivery (task.Acknowledger).
type deliveryAck struct{ d amqp.Delivery }

func (a deliveryAck) Ack() error              { return a.d.Ack(false) }
func (a deliveryAck) Nack(requeue bool) error { return a.d.Nack(false, requeue) }

// publisher adapts messaging.Publisher to task.Publisher.
type publisher struct{ p *messaging.Publisher }

func (p publisher) PublishResult(ctx context.Context, m task.Message) error {
	return p.p.Publish(ctx, messaging.Publishing{
		Exchange:      messaging.ResultsExchange,
		RoutingKey:    messaging.ResultsRoutingKey,
		MessageID:     m.MessageID,
		CorrelationID: m.CorrelationID,
		Body:          m.Body,
	})
}

func (p publisher) PublishRetry(ctx context.Context, m task.Message, queue string, delay task.RetryDelay) error {
	return p.p.Publish(ctx, messaging.Publishing{
		Exchange:      messaging.ExchangeRetry,
		RoutingKey:    queue, // the retry queue dead-letters the copy back to it
		Headers:       map[string]string{messaging.HeaderRetryDelay: string(delay)},
		MessageID:     m.MessageID,
		CorrelationID: m.CorrelationID,
		Body:          m.Body,
	})
}
