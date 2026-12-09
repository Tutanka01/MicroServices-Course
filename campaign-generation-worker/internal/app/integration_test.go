//go:build integration

// Walking skeleton against the dev broker (make dev-up), as the
// generation-worker user. That user may not write to the task queues directly,
// so tasks are injected through campaign.retry (10s tier: 167 ms with the demo
// definitions) and come back to campaign.generation. It may not read
// campaign.results or the dead-letter queue either: they are observed through
// the message counts of passive declares, and, when GW_TEST_OBSERVER_AMQP_URL
// names a user allowed to read them, through their messages.
//
// The retry tests need the demo definitions (retry delays of 167 ms, 1 s, 5 s).
package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/client"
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
	stop := launchWorker(t, cfg, conn, handlers)
	t.Cleanup(func() { require.NoError(t, stop(45*time.Second), "clean stop") })
}

// launchWorker runs the worker with handlers, waits until it consumes
// campaign.generation, and returns the function that stops it (SIGTERM) and
// waits at most limit for Run to return.
func launchWorker(t *testing.T, cfg config.Config, conn *amqp.Connection, handlers map[domain.TaskType]task.Handler) func(limit time.Duration) error {
	t.Helper()
	_, before := queueStats(t, conn, messaging.QueueGeneration)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, cfg, slog.New(slog.NewJSONHandler(io.Discard, nil)), Options{Replica: "it", Handlers: handlers})
	}()
	var once sync.Once
	var stopErr error
	stop := func(limit time.Duration) error {
		once.Do(func() {
			cancel()
			select {
			case stopErr = <-done:
			case <-time.After(limit):
				stopErr = fmt.Errorf("worker did not stop within %s", limit)
			}
		})
		return stopErr
	}
	t.Cleanup(func() { _ = stop(45 * time.Second) })
	require.Eventually(t, func() bool {
		_, n := queueStats(t, conn, messaging.QueueGeneration)
		return n > before
	}, 10*time.Second, 50*time.Millisecond, "worker consumes campaign.generation")
	return stop
}

// inject puts body in campaign.generation through the retry exchange.
func inject(t *testing.T, conn *amqp.Connection, body []byte) {
	t.Helper()
	injectTo(t, conn, messaging.QueueGeneration, body)
}

// injectTo puts body in queue through the retry exchange.
func injectTo(t *testing.T, conn *amqp.Connection, queue string, body []byte) {
	t.Helper()
	pub, err := messaging.NewPublisher(conn, 5*time.Second, "integration-test")
	require.NoError(t, err)
	defer func() { _ = pub.Close() }()
	require.NoError(t, pub.Publish(context.Background(), messaging.Publishing{
		Exchange:   messaging.ExchangeRetry,
		RoutingKey: queue,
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

// Step 4.3 end to end: the real worker (dev stubs) packages 3 delivered files,
// 1 failed asset and 1 delivered asset whose file is gone → a ZIP with 3 files
// and 2 missing; then a job where every asset failed → a manifest-only ZIP.
// Needs the campaign.results exchange.
func TestIntegrationPackageTaskEndToEnd(t *testing.T) {
	cfg := testConfig(t)
	conn := dialTest(t, cfg)
	stub, url := devStubs(t)
	stubCfg := handlerConfig(t, url)
	cfg.Services, cfg.LLM.SimControlFile = stubCfg.Services, stubCfg.LLM.SimControlFile
	startWorker(t, cfg, conn, nil) // nil: the handlers built from the configuration

	files, err := client.NewFileService(url, client.Options{})
	require.NoError(t, err)
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	store := func(taskID, contentType string, content []byte) string {
		f, err := files.Upload(t.Context(), client.Upload{
			CompanyID: "company_001", CampaignID: "cmp_123", TaskID: taskID, Run: 1, Kind: client.FileKindAsset,
			ContentType: contentType, Body: bytes.NewReader(content), Size: int64(len(content)),
		})
		require.NoError(t, err)
		return f.FileID
	}
	post := []byte("# Post\n\nHello.\n")
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1}, 2048)...)
	mp4 := append([]byte("\x00\x00\x00\x18ftypmp42"), bytes.Repeat([]byte{2}, 4096)...)
	postID := store("task_it_post_"+suffix, "text/markdown", post)
	pngID := store("task_it_image_"+suffix, "image/png", png)
	mp4ID := store("task_it_video_"+suffix, "video/mp4", mp4)

	run := func(taskID string, assets ...map[string]any) (map[string][]byte, task.Manifest) {
		t.Helper()
		before, _ := queueStats(t, conn, messaging.QueueResults)
		injectTo(t, conn, messaging.QueuePackage, packageTask(t, taskID, assets...))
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
		require.Len(t, stored, 1, "one package stored for the task")
		assert.Equal(t, "package", stored[0].Kind)
		assert.Equal(t, "application/zip", stored[0].ContentType)
		data, ok := stub.Content(stored[0].FileID)
		require.True(t, ok)
		entries := openPackage(t, data)
		var m task.Manifest
		require.NoError(t, json.Unmarshal(entries[task.ManifestName], &m))
		return entries, m
	}

	entries, m := run("task_it_package_"+suffix,
		packageAsset("task_it_post_"+suffix, domain.TaskTypeText, domain.ChannelLinkedIn, domain.KindPost, postID, "text/markdown"),
		packageAsset("task_it_image_"+suffix, domain.TaskTypeMedia, domain.ChannelLinkedIn, "IMAGE", pngID, "image/png"),
		packageAsset("task_it_video_"+suffix, domain.TaskTypeMedia, domain.ChannelTikTok, "VIDEO", mp4ID, "video/mp4"),
		packageAsset("task_it_caption_"+suffix, domain.TaskTypeText, domain.ChannelInstagram, domain.KindCaption, "", ""),
		packageAsset("task_it_blog_"+suffix, domain.TaskTypeText, domain.ChannelWeb, domain.KindBlogArticle,
			"file_aaaaaaaaaaaaaaaaaaaaaaaaaa", "text/markdown"), // never stored
	)
	assert.Len(t, entries, 4, "3 files and the manifest")
	assert.Equal(t, post, entries["linkedin/post.md"])
	assert.Equal(t, png, entries["linkedin/image.png"])
	assert.Equal(t, mp4, entries["tiktok/video.mp4"])
	assert.Equal(t, task.PackagePartiallySucceeded, m.Status)
	assert.Len(t, m.Delivered, 3)
	require.Len(t, m.Missing, 2)
	assert.Equal(t, "AI_PROVIDER_TIMEOUT", m.Missing[0].Error.Code)
	assert.Equal(t, "INPUT_NOT_FOUND", m.Missing[1].Error.Code)

	entries, m = run("task_it_package_failed_"+suffix,
		packageAsset("task_it_caption_"+suffix, domain.TaskTypeText, domain.ChannelInstagram, domain.KindCaption, "", ""),
		packageAsset("task_it_video2_"+suffix, domain.TaskTypeMedia, domain.ChannelTikTok, "VIDEO", "", ""),
	)
	assert.Len(t, entries, 1, "manifest-only ZIP")
	assert.Equal(t, task.PackageFailed, m.Status)
	assert.Len(t, m.Missing, 2)
}

// attemptRecorder wraps a handler and records the attempt and the time of
// each call.
type attemptRecorder struct {
	h        task.Handler
	mu       sync.Mutex
	attempts []int
	times    []time.Time
}

func (r *attemptRecorder) Handle(ctx context.Context, body []byte) ([]domain.ResultAsset, error) {
	var m struct {
		Attempt int `json:"attempt"`
	}
	_ = json.Unmarshal(body, &m)
	r.mu.Lock()
	r.attempts = append(r.attempts, m.Attempt)
	r.times = append(r.times, time.Now())
	r.mu.Unlock()
	return r.h.Handle(ctx, body)
}

func (r *attemptRecorder) calls() ([]int, []time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]int(nil), r.attempts...), append([]time.Time(nil), r.times...)
}

// simulatedWorker starts the worker with the real text handler (dev stubs and
// the simulator driven by control) and returns the recorder of its calls.
func simulatedWorker(t *testing.T, cfg config.Config, conn *amqp.Connection, control string) *attemptRecorder {
	t.Helper()
	_, url := devStubs(t)
	stubCfg := handlerConfig(t, url)
	cfg.Services, cfg.LLM.SimControlFile = stubCfg.Services, stubCfg.LLM.SimControlFile
	require.NoError(t, os.WriteFile(cfg.LLM.SimControlFile, []byte(control), 0o600))

	handlers, err := newHandlers(cfg, quietLogger, nil)
	require.NoError(t, err)
	rec := &attemptRecorder{h: handlers[domain.TaskTypeText]}
	handlers[domain.TaskTypeText] = rec
	startWorker(t, cfg, conn, handlers)
	return rec
}

// observerConn connects as the read-only observer of GW_TEST_OBSERVER_AMQP_URL
// (read access to campaign.results and campaign.dead-letter); nil when unset.
func observerConn(t *testing.T) *amqp.Connection {
	t.Helper()
	raw := os.Getenv("GW_TEST_OBSERVER_AMQP_URL")
	if raw == "" {
		return nil
	}
	conn, err := messaging.Dial(context.Background(), messaging.DialConfig{
		URL: raw, Heartbeat: 10 * time.Second, ConnectTimeout: 5 * time.Second, Name: "integration-test-observer",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// takeMessages gets every message of queue (dev broker only: the others are
// consumed too) and returns the bodies of those about taskID, in order.
func takeMessages(t *testing.T, conn *amqp.Connection, queue, taskID string) []map[string]any {
	t.Helper()
	ch, err := conn.Channel()
	require.NoError(t, err)
	defer func() { _ = ch.Close() }()
	var out []map[string]any
	for {
		d, ok, err := ch.Get(queue, false)
		require.NoError(t, err)
		if !ok {
			return out
		}
		require.NoError(t, d.Ack(false))
		var m map[string]any
		if json.Unmarshal(d.Body, &m) == nil && m["taskId"] == taskID {
			out = append(out, m)
		}
	}
}

// Step 3.2: a provider that always answers 5xx → exactly 4 attempts, each one
// coming back through campaign.generation after its retry delay, 4
// task.started, 1 task.failed (retries exhausted), 1 message in the DLQ.
func TestIntegrationRetriesThenDeadLetters(t *testing.T) {
	cfg := testConfig(t)
	conn := dialTest(t, cfg)
	observer := observerConn(t)
	rec := simulatedWorker(t, cfg, conn, `{"latencyMs": [0, 0], "errorRate": 1, "errorType": "5xx"}`)

	taskID := "task_it_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	results, _ := queueStats(t, conn, messaging.QueueResults)
	dead, _ := queueStats(t, conn, deadLetterQueue)
	inject(t, conn, textTask(t, taskID, map[string]any{}))

	require.Eventually(t, func() bool {
		r, _ := queueStats(t, conn, messaging.QueueResults)
		d, _ := queueStats(t, conn, deadLetterQueue)
		return r == results+domain.MaxAttempts+1 && d == dead+1
	}, 30*time.Second, 100*time.Millisecond, "4 task.started + 1 task.failed published, the task dead-lettered")
	assert.Never(t, func() bool {
		attempts, _ := rec.calls()
		return len(attempts) > domain.MaxAttempts
	}, time.Second, 100*time.Millisecond, "no fifth attempt")

	attempts, times := rec.calls()
	require.Equal(t, []int{1, 2, 3, 4}, attempts)
	// Each retry waited in its retry queue (demo TTLs 167 ms, 1 s, 5 s) before
	// coming back to campaign.generation, the only queue the handler reads.
	for i, least := range []time.Duration{150 * time.Millisecond, 900 * time.Millisecond, 4500 * time.Millisecond} {
		assert.GreaterOrEqual(t, times[i+1].Sub(times[i]), least, "wait before attempt %d", i+2)
	}

	if observer == nil {
		t.Log("GW_TEST_OBSERVER_AMQP_URL not set: result messages checked by count only")
		return
	}
	msgs := takeMessages(t, observer, messaging.QueueResults, taskID)
	require.Len(t, msgs, domain.MaxAttempts+1)
	for i, m := range msgs[:domain.MaxAttempts] {
		assert.Equal(t, domain.MessageTypeStarted, m["messageType"])
		assert.InDelta(t, i+1, m["attempt"], 0)
	}
	failed := msgs[domain.MaxAttempts]
	assert.Equal(t, domain.MessageTypeFailed, failed["messageType"])
	assert.InDelta(t, domain.MaxAttempts, failed["attempt"], 0)
	errObj := failed["error"].(map[string]any)
	assert.Equal(t, string(domain.CodeAIProviderUnavailable), errObj["code"])
	assert.Equal(t, true, errObj["retryable"])
	assert.Equal(t, true, errObj["retriesExhausted"])

	deadMsgs := takeMessages(t, observer, deadLetterQueue, taskID)
	require.Len(t, deadMsgs, 1)
	assert.InDelta(t, domain.MaxAttempts, deadMsgs[0]["attempt"], 0, "the last attempt is dead-lettered")
}

// Step 3.2: a rejected request is not retried: 1 attempt, task.started +
// task.failed, 1 message in the DLQ.
func TestIntegrationRejectedFailsAtOnce(t *testing.T) {
	cfg := testConfig(t)
	conn := dialTest(t, cfg)
	observer := observerConn(t)
	rec := simulatedWorker(t, cfg, conn, `{"latencyMs": [0, 0], "errorRate": 1, "errorType": "rejected"}`)

	taskID := "task_it_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	results, _ := queueStats(t, conn, messaging.QueueResults)
	dead, _ := queueStats(t, conn, deadLetterQueue)
	inject(t, conn, textTask(t, taskID, map[string]any{}))

	require.Eventually(t, func() bool {
		r, _ := queueStats(t, conn, messaging.QueueResults)
		d, _ := queueStats(t, conn, deadLetterQueue)
		return r == results+2 && d == dead+1
	}, 15*time.Second, 100*time.Millisecond, "task.started + task.failed published, the task dead-lettered")
	assert.Never(t, func() bool {
		attempts, _ := rec.calls()
		return len(attempts) > 1
	}, 1500*time.Millisecond, 100*time.Millisecond, "no retry")
	attempts, _ := rec.calls()
	assert.Equal(t, []int{1}, attempts)

	if observer == nil {
		return
	}
	msgs := takeMessages(t, observer, messaging.QueueResults, taskID)
	require.Len(t, msgs, 2)
	assert.Equal(t, domain.MessageTypeStarted, msgs[0]["messageType"])
	assert.Equal(t, domain.MessageTypeFailed, msgs[1]["messageType"])
	errObj := msgs[1]["error"].(map[string]any)
	assert.Equal(t, string(domain.CodeAIProviderRejected), errObj["code"])
	assert.Equal(t, false, errObj["retriesExhausted"])
	assert.Len(t, takeMessages(t, observer, deadLetterQueue, taskID), 1)
}

// Step 3.3 through the broker: once the breaker is open (5 provider failures,
// open for 30 s at TIME_SCALE=1), a task is deferred 3 times with the same
// attempt through campaign.retry.60s; the deferrals header survives the
// dead-lettering back to campaign.generation, so the 4th CIRCUIT_OPEN uses
// an attempt, and the run ends after attempt 4.
func TestIntegrationOpenBreakerDefersTasks(t *testing.T) {
	cfg := testConfig(t)
	conn := dialTest(t, cfg)
	observer := observerConn(t)
	rec := simulatedWorker(t, cfg, conn, `{"latencyMs": [0, 0], "errorRate": 1, "errorType": "5xx"}`)

	// Task A uses 4 attempts: 4 provider failures, the breaker stays closed.
	dead, _ := queueStats(t, conn, deadLetterQueue)
	inject(t, conn, textTask(t, "task_it_a_"+strconv.FormatInt(time.Now().UnixNano(), 36), map[string]any{}))
	require.Eventually(t, func() bool {
		d, _ := queueStats(t, conn, deadLetterQueue)
		return d == dead+1
	}, 30*time.Second, 100*time.Millisecond, "task A dead-lettered")
	before, _ := rec.calls()

	// Task B: attempt 1 is the 5th failure and opens the breaker.
	taskB := "task_it_b_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	results, _ := queueStats(t, conn, messaging.QueueResults)
	inject(t, conn, textTask(t, taskB, map[string]any{}))
	require.Eventually(t, func() bool {
		d, _ := queueStats(t, conn, deadLetterQueue)
		return d == dead+2
	}, 45*time.Second, 100*time.Millisecond, "task B dead-lettered")

	attempts, _ := rec.calls()
	assert.Equal(t, []int{1, 2, 2, 2, 2, 3, 4}, attempts[len(before):],
		"attempt 2 deferred 3 times, then CIRCUIT_OPEN uses attempts")
	r, _ := queueStats(t, conn, messaging.QueueResults)
	assert.Equal(t, results+8, r, "7 task.started (one per processed delivery) + 1 task.failed")

	if observer == nil {
		return
	}
	msgs := takeMessages(t, observer, messaging.QueueResults, taskB)
	require.Len(t, msgs, 8)
	failed := msgs[7]
	assert.Equal(t, domain.MessageTypeFailed, failed["messageType"])
	errObj := failed["error"].(map[string]any)
	assert.Equal(t, string(domain.CodeCircuitOpen), errObj["code"])
	assert.Equal(t, true, errObj["retriesExhausted"])
}

// blockingHandler signals each call on started, then runs fn.
func blockingHandler(started chan<- struct{}, fn func(ctx context.Context) ([]domain.ResultAsset, error)) task.Handler {
	return task.HandlerFunc(func(ctx context.Context, _ []byte) ([]domain.ResultAsset, error) {
		started <- struct{}{}
		return fn(ctx)
	})
}

func succeedingHandler() task.Handler {
	return task.HandlerFunc(func(context.Context, []byte) ([]domain.ResultAsset, error) {
		return []domain.ResultAsset{{FileID: "file_it", Kind: domain.KindPost, ContentType: "text/markdown", SizeBytes: 1}}, nil
	})
}

// countTypes counts the messageType of msgs.
func countTypes(msgs []map[string]any) map[string]int {
	n := map[string]int{}
	for _, m := range msgs {
		n[m["messageType"].(string)]++
	}
	return n
}

// Step 3.5: SIGTERM while a task runs past the grace → the task is abandoned
// and requeued (no task.failed), the worker stops within grace + 3 s, and the
// next worker processes the redelivery: one task.succeeded in total.
func TestIntegrationShutdownRequeuesAbandonedTask(t *testing.T) {
	cfg := testConfig(t)
	cfg.ShutdownGrace = time.Second
	conn := dialTest(t, cfg)
	observer := observerConn(t)

	started := make(chan struct{}, 1)
	stop := launchWorker(t, cfg, conn, map[domain.TaskType]task.Handler{
		domain.TaskTypeText: blockingHandler(started, func(ctx context.Context) ([]domain.ResultAsset, error) {
			<-ctx.Done() // runs until abandoned, then reports the cut call as a task error
			return nil, domain.NewError(domain.CodeAIProviderTimeout, ctx.Err())
		}),
	})

	taskID := "task_it_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	results, _ := queueStats(t, conn, messaging.QueueResults)
	dead, _ := queueStats(t, conn, deadLetterQueue)
	queued, _ := queueStats(t, conn, messaging.QueueGeneration)
	inject(t, conn, textTask(t, taskID, map[string]any{}))
	select {
	case <-started:
	case <-time.After(15 * time.Second):
		t.Fatal("task not started")
	}

	begin := time.Now()
	require.NoError(t, stop(15*time.Second), "clean stop")
	assert.Less(t, time.Since(begin), cfg.ShutdownGrace+abandonTimeout+2*time.Second, "bounded stop")
	assert.GreaterOrEqual(t, time.Since(begin), cfg.ShutdownGrace, "the task had its grace")

	require.Eventually(t, func() bool {
		q, _ := queueStats(t, conn, messaging.QueueGeneration)
		return q == queued+1
	}, 5*time.Second, 50*time.Millisecond, "the abandoned task is back in campaign.generation")
	r, _ := queueStats(t, conn, messaging.QueueResults)
	assert.Equal(t, results+1, r, "only task.started, no task.failed")
	d, _ := queueStats(t, conn, deadLetterQueue)
	assert.Equal(t, dead, d, "not dead-lettered")

	// The next worker processes the redelivery.
	startWorker(t, cfg, conn, map[domain.TaskType]task.Handler{domain.TaskTypeText: succeedingHandler()})
	require.Eventually(t, func() bool {
		r, _ := queueStats(t, conn, messaging.QueueResults)
		return r == results+3
	}, 15*time.Second, 50*time.Millisecond, "task.started + task.succeeded of the redelivery")

	if observer == nil {
		return
	}
	msgs := takeMessages(t, observer, messaging.QueueResults, taskID)
	assert.Equal(t, map[string]int{domain.MessageTypeStarted: 2, domain.MessageTypeSucceeded: 1}, countTypes(msgs))
}

// Step 3.5: SIGTERM while a task runs, the task ends within the grace → the
// worker waits for it, its result is published and its delivery acked.
func TestIntegrationShutdownWaitsForTaskWithinGrace(t *testing.T) {
	cfg := testConfig(t)
	cfg.ShutdownGrace = 10 * time.Second
	conn := dialTest(t, cfg)
	observer := observerConn(t)

	started := make(chan struct{}, 1)
	release := make(chan struct{})
	stop := launchWorker(t, cfg, conn, map[domain.TaskType]task.Handler{
		domain.TaskTypeText: blockingHandler(started, func(ctx context.Context) ([]domain.ResultAsset, error) {
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return succeedingHandler().Handle(ctx, nil)
		}),
	})

	taskID := "task_it_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	results, _ := queueStats(t, conn, messaging.QueueResults)
	queued, _ := queueStats(t, conn, messaging.QueueGeneration)
	inject(t, conn, textTask(t, taskID, map[string]any{}))
	select {
	case <-started:
	case <-time.After(15 * time.Second):
		t.Fatal("task not started")
	}

	stopped := make(chan error, 1)
	go func() { stopped <- stop(30 * time.Second) }()
	select {
	case err := <-stopped:
		t.Fatalf("stopped before the task ended: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	close(release)
	require.NoError(t, <-stopped, "clean stop")

	r, _ := queueStats(t, conn, messaging.QueueResults)
	assert.Equal(t, results+2, r, "task.started + task.succeeded")
	q, _ := queueStats(t, conn, messaging.QueueGeneration)
	assert.Equal(t, queued, q, "acked, not requeued")

	if observer == nil {
		return
	}
	msgs := takeMessages(t, observer, messaging.QueueResults, taskID)
	assert.Equal(t, map[string]int{domain.MessageTypeStarted: 1, domain.MessageTypeSucceeded: 1}, countTypes(msgs))
}

// Step 3.5: a task that ignores its cancellation cannot hold the stop: after
// the grace and abandonTimeout, the connection is closed, Run returns and
// RabbitMQ requeues the delivery.
func TestIntegrationShutdownIsBoundedEvenForAStuckTask(t *testing.T) {
	cfg := testConfig(t)
	cfg.ShutdownGrace = time.Second
	conn := dialTest(t, cfg)

	started := make(chan struct{}, 1)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	stop := launchWorker(t, cfg, conn, map[domain.TaskType]task.Handler{
		domain.TaskTypeText: blockingHandler(started, func(context.Context) ([]domain.ResultAsset, error) {
			<-release // ignores its context
			return nil, nil
		}),
	})

	taskID := "task_it_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	queued, _ := queueStats(t, conn, messaging.QueueGeneration)
	inject(t, conn, textTask(t, taskID, map[string]any{}))
	select {
	case <-started:
	case <-time.After(15 * time.Second):
		t.Fatal("task not started")
	}

	begin := time.Now()
	require.NoError(t, stop(15*time.Second), "clean stop")
	elapsed := time.Since(begin)
	assert.GreaterOrEqual(t, elapsed, cfg.ShutdownGrace+abandonTimeout)
	assert.Less(t, elapsed, cfg.ShutdownGrace+abandonTimeout+2*time.Second)
	require.Eventually(t, func() bool {
		q, _ := queueStats(t, conn, messaging.QueueGeneration)
		return q == queued+1
	}, 5*time.Second, 50*time.Millisecond, "the delivery is back in campaign.generation")
	// Take it out, so that it does not reach the workers of other tests (the
	// test user may read campaign.generation).
	assert.Len(t, takeMessages(t, conn, messaging.QueueGeneration, taskID), 1)
}
