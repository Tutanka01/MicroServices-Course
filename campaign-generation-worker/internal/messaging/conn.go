// Package messaging talks to RabbitMQ: the connection, the publisher with
// broker confirms, and the passive check of the topology.
//
// The worker never declares the topology: the broker owner does, in one shared
// definitions file (docs/design.md §1; dev copy in deploy/rabbitmq). It imports
// no other internal package.
package messaging

import (
	"context"
	"fmt"
	"net"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// Topology names (shared definitions file).
const (
	QueueGeneration = "campaign.generation"
	QueuePackage    = "campaign.package"
	QueueResults    = "campaign.results"
	ExchangeRetry   = "campaign.retry"
	// Results go to the queue campaign.results through the default exchange.
	// The shared topology does not allow it yet (write on amq.default is
	// refused); this changes once the broker owner adds the agreed route.
	ResultsExchange   = ""
	ResultsRoutingKey = QueueResults
	// HeaderRetryDelay selects the retry queue on ExchangeRetry. It must not
	// start with "x-": RabbitMQ ignores those headers for matching.
	HeaderRetryDelay = "retry-delay"
)

// DialConfig configures the connection.
type DialConfig struct {
	// URL holds the password: never log it.
	URL       string
	Heartbeat time.Duration
	// ConnectTimeout bounds the TCP connection and the AMQP handshake.
	ConnectTimeout time.Duration
	// Name shows up in the management UI ("generation-worker@<replica>").
	Name string
}

// Dial opens a connection with an explicit heartbeat and a connection name.
func Dial(ctx context.Context, cfg DialConfig) (*amqp.Connection, error) {
	props := amqp.NewConnectionProperties()
	props.SetClientConnectionName(cfg.Name)
	conn, err := amqp.DialConfig(cfg.URL, amqp.Config{
		Heartbeat:  cfg.Heartbeat,
		Locale:     "en_US",
		Properties: props,
		Dial: func(network, addr string) (net.Conn, error) {
			d := net.Dialer{Timeout: cfg.ConnectTimeout}
			c, err := d.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			// Bound the handshake; the library clears the deadline afterwards.
			if err := c.SetDeadline(time.Now().Add(cfg.ConnectTimeout)); err != nil {
				_ = c.Close()
				return nil, err
			}
			return c, nil
		},
	})
	if err != nil {
		// The error never contains the URL.
		return nil, fmt.Errorf("connect to rabbitmq: %w", err)
	}
	return conn, nil
}
