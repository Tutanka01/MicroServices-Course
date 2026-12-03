package app

import (
	"context"
	"strconv"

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
		Exchange:      messaging.ExchangeResults,
		RoutingKey:    messaging.ResultsRoutingKey,
		MessageID:     m.MessageID,
		CorrelationID: m.CorrelationID,
		Body:          m.Body,
	})
}

func (p publisher) PublishRetry(ctx context.Context, m task.Message, r task.Retry) error {
	return p.p.Publish(ctx, messaging.Publishing{
		Exchange:   messaging.ExchangeRetry,
		RoutingKey: r.Queue, // the retry queue dead-letters the copy back to it
		Headers: map[string]string{
			messaging.HeaderRetryDelay: string(r.Delay),
			// Dead-lettering keeps the headers: the copy comes back with it.
			task.HeaderDeferrals: strconv.Itoa(r.Deferrals),
		},
		MessageID:     m.MessageID,
		CorrelationID: m.CorrelationID,
		Body:          m.Body,
	})
}
