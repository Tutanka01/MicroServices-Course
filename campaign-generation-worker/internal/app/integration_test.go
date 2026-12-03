//go:build integration

// Walking skeleton against the dev broker (make dev-up), as the
// generation-worker user. That user may not write to the task queues directly,
// so tasks are injected through campaign.retry (10s tier: 167 ms with the demo
// definitions) and come back to campaign.generation. It may not read
// campaign.results or the dead-letter queue either: they are observed through
// the message counts of passive declares.
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/config"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/devstubs"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/messaging"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/task"
)

const deadLetterQueue = "campaign.dead-letter"

func testConfig(t *testing.T) config.Config {
	t.Helper()
	raw := os.Getenv("GW_TEST_AMQP_URL")
	if raw == "" {
		t.Skip("GW_TEST_AMQP_URL not set")
	}
	u, err := url.Parse(raw)
	require.NoError(t, err)
	pass, _ := u.User.Password()
	vhost := "/"
	if p := u.Path; len(p) > 1 {
		vhost, err = url.PathUnescape(p[1:])
		require.NoError(t, err)
	}
	cfg, err := config.LoadFrom(map[string]string{
		"GW_AMQP_HOST":          u.Hostname(),
		"GW_AMQP_PORT":          u.Port(),
		"GW_AMQP_USER":          u.User.Username(),
		"GW_AMQP_PASSWORD":      pass,
		"GW_AMQP_VHOST":         vhost,
		"GW_DB_PATH":            filepath.Join(t.TempDir(), "generation.db"),
		"GW_HTTP_ADDR":          "127.0.0.1:0", // any free port
		"GW_BEST_PRACTICES_URL": "http://best-practices:8080",
		"GW_AUTH_COMPANY_URL":   "http://auth-company:8080",
		"GW_FILE_SERVICE_URL":   "http://file-service:8080",
	})
	require.NoError(t, err)
	return cfg
}

func dialTest(t *testing.T, cfg config.Config) *amqp.Connection {
	t.Helper()
	conn, err := messaging.Dial(context.Background(), messaging.DialConfig{
		URL: cfg.AMQP.URL(), Heartbeat: 10 * time.Second, ConnectTimeout: 5 * time.Second, Name: "integration-test",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// queueStats returns the ready messages and the consumers of a queue.
func queueStats(t *testing.T, conn *amqp.Connection, queue string) (messages, consumers int) {
	t.Helper()
	ch, err := conn.Channel()
	require.NoError(t, err)
	defer func() { _ = ch.Close() }()
	q, err := ch.QueueDeclarePassive(queue, true, false, false, false, nil)
	require.NoError(t, err)
	return q.Messages, q.Consumers
}

// startWorker runs the worker with handlers until the test ends, and waits
// until it consumes campaign.generation.
func startWorker(t *testing.T, cfg config.Config, conn *amqp.Connection, handlers map[domain.TaskType]task.Handler) {
	t.Helper()
	_, before := queueStats(t, conn, messaging.QueueGeneration)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, cfg, slog.New(slog.NewJSONHandler(io.Discard, nil)), Options{Replica: "it", Handlers: handlers})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			require.NoError(t, err, "clean stop")
		case <-time.After(45 * time.Second):
			t.Error("worker did not stop")
		}
	})
	require.Eventually(t, func() bool {
		_, n := queueStats(t, conn, messaging.QueueGeneration)
		return n > before
	}, 10*time.Second, 50*time.Millisecond, "worker consumes campaign.generation")
}

// inject puts body in campaign.generation through the retry exchange.
func inject(t *testing.T, conn *amqp.Connection, body []byte) {
	t.Helper()
	pub, err := messaging.NewPublisher(conn, 5*time.Second, "integration-test")
	require.NoError(t, err)
	defer func() { _ = pub.Close() }()
	require.NoError(t, pub.Publish(context.Background(), messaging.Publishing{
		Exchange:   messaging.ExchangeRetry,
		RoutingKey: messaging.QueueGeneration,
		Headers:    map[string]string{messaging.HeaderRetryDelay: "10s"},
		MessageID:  fmt.Sprintf("msg_it_%d", time.Now().UnixNano()),
		Body:       body,
	}))
}

func TestIntegrationMalformedTaskIsDeadLettered(t *testing.T) {
	cfg := testConfig(t)
	conn := dialTest(t, cfg)
	startWorker(t, cfg, conn, nil)

	before, _ := queueStats(t, conn, deadLetterQueue)
	inject(t, conn, []byte("not json"))
	require.Eventually(t, func() bool {
		n, _ := queueStats(t, conn, deadLetterQueue)
		return n == before+1
	}, 15*time.Second, 100*time.Millisecond, "the malformed task lands in %s", deadLetterQueue)
}

// Task in → task.started + task.succeeded out. Needs the campaign.results
// exchange in the shared definitions.
func TestIntegrationTaskSucceeds(t *testing.T) {
	cfg := testConfig(t)
	conn := dialTest(t, cfg)

	// Fail fast, before injecting anything, if results cannot be published.
	probe, err := messaging.NewPublisher(conn, 5*time.Second, "integration-test")
	require.NoError(t, err)
	err = probe.Publish(context.Background(), messaging.Publishing{
		Exchange: messaging.ExchangeResults, RoutingKey: messaging.ResultsRoutingKey,
		MessageID: fmt.Sprintf("msg_it_probe_%d", time.Now().UnixNano()), Body: []byte(`{"integrationTestProbe":true}`),
	})
	_ = probe.Close()
	require.NoError(t, err, "the worker cannot publish to the campaign.results exchange")

	startWorker(t, cfg, conn, map[domain.TaskType]task.Handler{
		domain.TaskTypeText: task.HandlerFunc(func(context.Context, []byte) ([]domain.ResultAsset, error) {
			return []domain.ResultAsset{{FileID: "file_it", Kind: domain.KindPost, ContentType: "text/markdown", SizeBytes: 1}}, nil
		}),
	})

	raw, err := os.ReadFile(filepath.Join("..", "..", "contracts", "examples", "campaign.generation.requested.json"))
	require.NoError(t, err)
	var msg map[string]any
	require.NoError(t, json.Unmarshal(raw, &msg))
	msg["taskId"] = "task_it_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	body, err := json.Marshal(msg)
	require.NoError(t, err)

	before, _ := queueStats(t, conn, messaging.QueueResults)
	inject(t, conn, body)
	require.Eventually(t, func() bool {
		n, _ := queueStats(t, conn, messaging.QueueResults)
		return n == before+2
	}, 15*time.Second, 100*time.Millisecond, "task.started and task.succeeded published")
}

// Step 2.6 end to end: a LINKEDIN/POST task goes through the real text
// handler (dev stubs + simulator) → one Markdown file stored in the stub,
// task.started + task.succeeded published. Needs the campaign.results exchange.
func TestIntegrationTextTaskEndToEnd(t *testing.T) {
	cfg := testConfig(t)
	conn := dialTest(t, cfg)
	stub, url := devStubs(t)
	stubCfg := handlerConfig(t, url)
	cfg.Services, cfg.LLM.SimControlFile = stubCfg.Services, stubCfg.LLM.SimControlFile

	startWorker(t, cfg, conn, nil) // nil: the handlers built from the configuration

	taskID := "task_it_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	before, _ := queueStats(t, conn, messaging.QueueResults)
	inject(t, conn, textTask(t, taskID, map[string]any{}))
	require.Eventually(t, func() bool {
		n, _ := queueStats(t, conn, messaging.QueueResults)
		return n == before+2
	}, 20*time.Second, 100*time.Millisecond, "task.started and task.succeeded published")

	var stored []devstubs.FileInfo
	for _, f := range stub.Files() {
		if f.TaskID == taskID {
			stored = append(stored, f)
		}
	}
	require.Len(t, stored, 1, "one file stored for the task")
	assert.Equal(t, "text/markdown", stored[0].ContentType)
	assert.Equal(t, "linkedin_post.md", stored[0].Filename)
	content, ok := stub.Content(stored[0].FileID)
	require.True(t, ok)
	assert.Equal(t, stored[0].SizeBytes, int64(len(content)))
	assert.Contains(t, string(content), "#", "a LinkedIn post carries hashtags")
}
