//go:build integration

// Integration tests against a real broker loaded with the shared definitions
// (make dev-up). They connect as the generation-worker user, so they also
// check its permissions. Run with:
//
//	GW_TEST_AMQP_URL=amqp://generation-worker:<password>@localhost:5672/ make test-integration
package messaging_test

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/messaging"
)

func dial(t *testing.T) *amqp.Connection {
	t.Helper()
	url := os.Getenv("GW_TEST_AMQP_URL")
	if url == "" {
		t.Skip("GW_TEST_AMQP_URL not set")
	}
	conn, err := messaging.Dial(context.Background(), messaging.DialConfig{
		URL: url, Heartbeat: 10 * time.Second, ConnectTimeout: 5 * time.Second, Name: "generation-worker@integration-test",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func newPublisher(t *testing.T, conn *amqp.Connection) *messaging.Publisher {
	t.Helper()
	p, err := messaging.NewPublisher(conn, 5*time.Second, "generation-worker")
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })
	return p
}

func uniqueID(t *testing.T) string {
	return fmt.Sprintf("msg_it_%d", time.Now().UnixNano())
}

func TestIntegrationTopology(t *testing.T) {
	conn := dial(t)
	require.NoError(t, messaging.CheckTopology(conn, messaging.WorkerTopology),
		"passive declares must work with configure ^$")

	err := messaging.CheckTopology(conn, messaging.Topology{
		Queues:    []string{"campaign.missing"},
		Exchanges: []messaging.Exchange{{Name: "campaign.missing-exchange", Kind: amqp.ExchangeDirect}},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "queue campaign.missing")
	assert.Contains(t, err.Error(), "exchange campaign.missing-exchange")

	var w messaging.TopologyWatch
	require.NoError(t, w.WaitReady(context.Background(), conn, messaging.WorkerTopology,
		10*time.Millisecond, 50*time.Millisecond, slog.New(slog.DiscardHandler)))
	assert.True(t, w.OK())
}

func TestIntegrationPublishResult(t *testing.T) {
	p := newPublisher(t, dial(t))
	err := p.Publish(context.Background(), messaging.Publishing{
		Exchange:   messaging.ExchangeResults,
		RoutingKey: messaging.ResultsRoutingKey,
		MessageID:  uniqueID(t),
		Type:       "campaign.task.started",
		Body:       []byte(`{"integrationTest":true}`),
	})
	require.NoError(t, err, "the worker must be allowed to publish its results")
}

// A retry copy goes through campaign.retry, waits in campaign.retry.10s, then
// comes back to campaign.generation.
func TestIntegrationRetryRoundTrip(t *testing.T) {
	conn := dial(t)
	p := newPublisher(t, conn)
	id := uniqueID(t)
	require.NoError(t, p.Publish(context.Background(), messaging.Publishing{
		Exchange:   messaging.ExchangeRetry,
		RoutingKey: messaging.QueueGeneration,
		Headers:    map[string]string{messaging.HeaderRetryDelay: "10s"},
		MessageID:  id,
		Body:       []byte(`{"integrationTest":true}`),
	}))

	ch, err := conn.Channel()
	require.NoError(t, err)
	defer func() { _ = ch.Close() }()
	// The demo definitions use a 167 ms TTL; the real ones 10 s.
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		msg, ok, err := ch.Get(messaging.QueueGeneration, false)
		require.NoError(t, err)
		if !ok {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		if msg.MessageId != id {
			require.NoError(t, msg.Nack(false, true)) // not ours: leave it
			time.Sleep(50 * time.Millisecond)
			continue
		}
		require.NoError(t, msg.Ack(false))
		assert.Equal(t, "10s", msg.Headers[messaging.HeaderRetryDelay])
		assert.Equal(t, "application/json", msg.ContentType)
		return
	}
	t.Fatal("retry copy did not come back to campaign.generation")
}

func TestIntegrationUnroutable(t *testing.T) {
	p := newPublisher(t, dial(t))
	tests := map[string]messaging.Publishing{
		"unknown retry delay": {Exchange: messaging.ExchangeRetry, RoutingKey: messaging.QueueGeneration,
			Headers: map[string]string{messaging.HeaderRetryDelay: "7s"}},
		"no retry delay header": {Exchange: messaging.ExchangeRetry, RoutingKey: messaging.QueueGeneration},
	}
	for name, m := range tests {
		t.Run(name, func(t *testing.T) {
			m.MessageID, m.Body = uniqueID(t), []byte(`{}`)
			err := p.Publish(context.Background(), m)
			assert.ErrorIs(t, err, messaging.ErrUnroutable)
		})
	}
}

func TestIntegrationChannelClosedThenRecovers(t *testing.T) {
	p := newPublisher(t, dial(t))

	// The broker closes the channel: missing exchange (404) or not allowed (403).
	for _, exchange := range []string{"campaign.no-such-exchange", "amq.topic"} {
		err := p.Publish(context.Background(), messaging.Publishing{
			Exchange: exchange, RoutingKey: "x", MessageID: uniqueID(t), Body: []byte(`{}`),
		})
		assert.ErrorIs(t, err, messaging.ErrChannelClosed, exchange)
	}

	// The next publish opens a new channel.
	require.NoError(t, p.Publish(context.Background(), messaging.Publishing{
		Exchange: messaging.ExchangeResults, RoutingKey: messaging.ResultsRoutingKey,
		MessageID: uniqueID(t), Body: []byte(`{"integrationTest":true}`),
	}))
}
