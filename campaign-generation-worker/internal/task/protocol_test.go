package task_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/store"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/task"
)

// --- fakes ---

type published struct {
	msg   task.Message
	queue string
	delay task.RetryDelay
}

// fakePublisher records what is published. failResults / failRetries make the
// next N calls fail.
type fakePublisher struct {
	mu          sync.Mutex
	results     []published
	retries     []published
	failResults int
	failRetries int
}

func (p *fakePublisher) PublishResult(_ context.Context, m task.Message) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failResults > 0 {
		p.failResults--
		return errors.New("broker nack")
	}
	p.results = append(p.results, published{msg: m})
	return nil
}

func (p *fakePublisher) PublishRetry(_ context.Context, m task.Message, queue string, delay task.RetryDelay) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failRetries > 0 {
		p.failRetries--
		return errors.New("broker nack")
	}
	p.retries = append(p.retries, published{msg: m, queue: queue, delay: delay})
	return nil
}

// messageTypes lists the messageType of each published result.
func (p *fakePublisher) messageTypes(t *testing.T) []string {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	var types []string
	for _, r := range p.results {
		types = append(types, decode(t, r.msg.Body)["messageType"].(string))
	}
	return types
}

func (p *fakePublisher) last(t *testing.T) map[string]any {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	require.NotEmpty(t, p.results)
	return decode(t, p.results[len(p.results)-1].msg.Body)
}

type fakeAck struct{ acks, nacks, requeues int }

func (a *fakeAck) Ack() error { a.acks++; return nil }

func (a *fakeAck) Nack(requeue bool) error {
	if requeue {
		a.requeues++
	} else {
		a.nacks++
	}
	return nil
}

// countingHandler counts its calls and returns what fn returns.
type countingHandler struct {
	calls atomic.Int32
	fn    func(ctx context.Context) ([]domain.ResultAsset, error)
}

func (h *countingHandler) Handle(ctx context.Context, _ []byte) ([]domain.ResultAsset, error) {
	h.calls.Add(1)
	return h.fn(ctx)
}

var asset = domain.ResultAsset{FileID: "file_900", Kind: domain.KindPost, ContentType: "text/markdown", SizeBytes: 1834}

func succeed(context.Context) ([]domain.ResultAsset, error) { return []domain.ResultAsset{asset}, nil }

func failWith(code domain.Code) func(context.Context) ([]domain.ResultAsset, error) {
	return func(context.Context) ([]domain.ResultAsset, error) {
		return nil, domain.NewError(code, errors.New("detail"))
	}
}

// --- helpers ---

func decode(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal(body, &m))
	return m
}

// taskBody returns the text task fixture with the given run and attempt.
func taskBody(t *testing.T, run, attempt int) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "contracts", "examples", "campaign.generation.requested.json"))
	require.NoError(t, err)
	m := decode(t, raw)
	m["run"], m["attempt"] = run, attempt
	out, err := json.Marshal(m)
	require.NoError(t, err)
	return out
}

type env struct {
	log  *store.TaskLog
	pub  *fakePublisher
	h    *countingHandler
	proc *task.Processor
}

var fixedNow = time.Date(2026, 12, 2, 10, 15, 30, 123_000_000, time.UTC)

// newEnv returns a processor on the task log at path (a new one if empty).
func newEnv(t *testing.T, path string, fn func(context.Context) ([]domain.ResultAsset, error)) *env {
	t.Helper()
	if path == "" {
		path = filepath.Join(t.TempDir(), "generation.db")
	}
	l, err := store.Open(context.Background(), path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })

	e := &env{log: l, pub: &fakePublisher{}, h: &countingHandler{fn: fn}}
	e.proc = task.NewProcessor(task.Config{
		Log:                l,
		Publisher:          e.pub,
		Handlers:           map[domain.TaskType]task.Handler{domain.TaskTypeText: e.h},
		Deadlines:          map[domain.TaskType]time.Duration{domain.TaskTypeText: time.Second},
		PublishRetryBudget: 50 * time.Millisecond,
		Now:                func() time.Time { return fixedNow },
	})
	return e
}

func (e *env) deliver(ctx context.Context, body []byte) (task.Outcome, *fakeAck) {
	ack := &fakeAck{}
	return e.proc.Process(ctx, task.Delivery{Body: body, Ack: ack}), ack
}

// --- tests ---

func TestSuccess(t *testing.T) {
	e := newEnv(t, "", succeed)
	out, ack := e.deliver(context.Background(), taskBody(t, 1, 1))

	assert.Equal(t, task.OutcomeSucceeded, out)
	assert.Equal(t, 1, ack.acks)
	assert.Equal(t, []string{domain.MessageTypeStarted, domain.MessageTypeSucceeded}, e.pub.messageTypes(t))
	res := e.pub.last(t)
	assert.Equal(t, "2026-12-02T10:15:30.123Z", res["occurredAt"])
	assert.Equal(t, "file_900", res["assets"].([]any)[0].(map[string]any)["fileId"])

	entry, found, err := e.log.Get(context.Background(), "task_789_linkedin_post", 1)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, domain.StateSucceeded, entry.State)
}

// The same message delivered to two replicas sharing the task log: one handler
// call, identical results, the second delivery is a replay.
func TestRedeliveryOnAnotherReplicaReplays(t *testing.T) {
	path := filepath.Join(t.TempDir(), "generation.db")
	r1 := newEnv(t, path, succeed)
	r2 := newEnv(t, path, succeed)
	body := taskBody(t, 1, 1)

	out1, ack1 := r1.deliver(context.Background(), body)
	out2, ack2 := r2.deliver(context.Background(), body)

	assert.Equal(t, task.OutcomeSucceeded, out1)
	assert.Equal(t, task.OutcomeReplayed, out2)
	assert.Equal(t, 1, ack1.acks)
	assert.Equal(t, 1, ack2.acks)
	assert.Equal(t, int32(1), r1.h.calls.Load()+r2.h.calls.Load(), "one handler call in total")
	assert.Equal(t, []string{domain.MessageTypeSucceeded}, r2.pub.messageTypes(t), "no task.started on a replay")
	assert.Equal(t, r1.pub.results[1].msg, r2.pub.results[0].msg, "byte-identical result")
}

func TestNewRunIsProcessedAgain(t *testing.T) {
	e := newEnv(t, "", succeed)
	out1, _ := e.deliver(context.Background(), taskBody(t, 1, 1))
	out2, _ := e.deliver(context.Background(), taskBody(t, 2, 1))
	assert.Equal(t, task.OutcomeSucceeded, out1)
	assert.Equal(t, task.OutcomeSucceeded, out2)
	assert.Equal(t, int32(2), e.h.calls.Load())
	assert.InDelta(t, 2, e.pub.last(t)["run"], 0)
}

func TestRetryableErrorSchedulesRetry(t *testing.T) {
	e := newEnv(t, "", failWith(domain.CodeAIProviderUnavailable))
	body := taskBody(t, 1, 1)
	out, ack := e.deliver(context.Background(), body)

	assert.Equal(t, task.OutcomeRetried, out)
	assert.Equal(t, 1, ack.acks)
	assert.Equal(t, []string{domain.MessageTypeStarted}, e.pub.messageTypes(t), "no failed result before the last attempt")
	require.Len(t, e.pub.retries, 1)

	retry := e.pub.retries[0]
	assert.Equal(t, "campaign.generation", retry.queue)
	assert.Equal(t, task.RetryDelay10s, retry.delay)
	cp := decode(t, retry.msg.Body)
	orig := decode(t, body)
	assert.InDelta(t, 2, cp["attempt"], 0)
	assert.Equal(t, retry.msg.MessageID, cp["messageId"])
	assert.NotEqual(t, orig["messageId"], cp["messageId"])
	assert.Equal(t, orig["input"], cp["input"], "the rest of the task is kept")
	assert.Equal(t, orig["run"], cp["run"])

	entry, _, err := e.log.Get(context.Background(), "task_789_linkedin_post", 1)
	require.NoError(t, err)
	assert.Equal(t, domain.StateRetryScheduled, entry.State)
	assert.True(t, entry.RetryPublished)

	// The copy comes back as attempt 2 and succeeds.
	e.h.fn = succeed
	out, _ = e.deliver(context.Background(), retry.msg.Body)
	assert.Equal(t, task.OutcomeSucceeded, out)
	assert.InDelta(t, 2, e.pub.last(t)["attempt"], 0)
}

func TestRetryDelays(t *testing.T) {
	want := map[int]task.RetryDelay{1: task.RetryDelay10s, 2: task.RetryDelay60s, 3: task.RetryDelay300s}
	for attempt, delay := range want {
		e := newEnv(t, "", failWith(domain.CodeAIProviderTimeout))
		out, _ := e.deliver(context.Background(), taskBody(t, 1, attempt))
		require.Equal(t, task.OutcomeRetried, out)
		assert.Equal(t, delay, e.pub.retries[0].delay, "attempt %d", attempt)
	}
}

func TestLastAttemptFails(t *testing.T) {
	e := newEnv(t, "", failWith(domain.CodeAIProviderUnavailable))
	out, ack := e.deliver(context.Background(), taskBody(t, 1, domain.MaxAttempts))

	assert.Equal(t, task.OutcomeFailed, out)
	assert.Equal(t, 1, ack.nacks, "dead-lettered")
	assert.Empty(t, e.pub.retries)
	errObj := e.pub.last(t)["error"].(map[string]any)
	assert.Equal(t, "AI_PROVIDER_UNAVAILABLE", errObj["code"])
	assert.Equal(t, true, errObj["retriesExhausted"])
}

func TestPermanentErrorFailsAndReplays(t *testing.T) {
	e := newEnv(t, "", failWith(domain.CodeOutputConstraintViolation))
	body := taskBody(t, 1, 1)

	out, ack := e.deliver(context.Background(), body)
	assert.Equal(t, task.OutcomeFailed, out)
	assert.Equal(t, 1, ack.nacks)
	failed := e.pub.last(t)
	assert.Equal(t, false, failed["error"].(map[string]any)["retriesExhausted"])
	assert.NotContains(t, failed["error"].(map[string]any)["message"], "detail", "no technical detail in results")

	out, ack = e.deliver(context.Background(), body)
	assert.Equal(t, task.OutcomeReplayed, out)
	assert.Equal(t, 1, ack.nacks, "a replayed failure is dead-lettered again")
	assert.Equal(t, int32(1), e.h.calls.Load())
}

func TestPoisonMessage(t *testing.T) {
	e := newEnv(t, "", nil)
	body := taskBody(t, 1, 1)
	// Each delivery is abandoned (the worker "crashes" or stops mid-task).
	for range task.DefaultMaxDeliveries {
		ctx, cancel := context.WithCancel(context.Background())
		e.h.fn = func(ctx context.Context) ([]domain.ResultAsset, error) {
			cancel()
			<-ctx.Done()
			return nil, ctx.Err()
		}
		out, ack := e.deliver(ctx, body)
		require.Equal(t, task.OutcomeRequeued, out)
		require.Equal(t, 1, ack.requeues)
	}

	out, ack := e.deliver(context.Background(), body)
	assert.Equal(t, task.OutcomeFailed, out)
	assert.Equal(t, 1, ack.nacks)
	assert.Equal(t, int32(task.DefaultMaxDeliveries), e.h.calls.Load(), "the handler is not called again")
	errObj := e.pub.last(t)["error"].(map[string]any)
	assert.Equal(t, "INTERNAL_ERROR", errObj["code"])
	assert.Equal(t, false, errObj["retryable"])
}

func TestMalformedMessageIsDeadLettered(t *testing.T) {
	e := newEnv(t, "", succeed)
	for _, body := range [][]byte{[]byte("not json"), []byte(`{"taskId": "../../etc"}`)} {
		out, ack := e.deliver(context.Background(), body)
		assert.Equal(t, task.OutcomeDeadLettered, out)
		assert.Equal(t, 1, ack.nacks)
	}
	assert.Empty(t, e.pub.results)
	assert.Zero(t, e.h.calls.Load())
}

func TestResultPublishFailureRequeuesThenReplays(t *testing.T) {
	e := newEnv(t, "", succeed)
	body := taskBody(t, 1, 1)
	e.pub.failResults = 1000 // started and succeeded both fail during the budget

	out, ack := e.deliver(context.Background(), body)
	assert.Equal(t, task.OutcomeRequeued, out)
	assert.Equal(t, 1, ack.requeues)
	assert.Zero(t, ack.acks, "never ack without a confirmed outcome")

	e.pub.failResults = 0
	out, ack = e.deliver(context.Background(), body)
	assert.Equal(t, task.OutcomeReplayed, out)
	assert.Equal(t, 1, ack.acks)
	assert.Equal(t, int32(1), e.h.calls.Load())
	assert.Equal(t, []string{domain.MessageTypeSucceeded}, e.pub.messageTypes(t))
}

func TestRetryPublishFailureRequeuesThenRepublishes(t *testing.T) {
	e := newEnv(t, "", failWith(domain.CodeAIProviderRateLimited))
	body := taskBody(t, 1, 1)
	e.pub.failRetries = 1000

	out, ack := e.deliver(context.Background(), body)
	assert.Equal(t, task.OutcomeRequeued, out)
	assert.Equal(t, 1, ack.requeues)

	e.pub.failRetries = 0
	out, ack = e.deliver(context.Background(), body)
	assert.Equal(t, task.OutcomeRetried, out)
	assert.Equal(t, 1, ack.acks)
	assert.Len(t, e.pub.retries, 1)
	assert.Equal(t, int32(1), e.h.calls.Load(), "the retry copy is rebuilt without running the task again")
}

func TestStaleAttemptIsDropped(t *testing.T) {
	e := newEnv(t, "", failWith(domain.CodeAIProviderUnavailable))
	_, _ = e.deliver(context.Background(), taskBody(t, 1, 1))
	e.h.fn = succeed
	_, _ = e.deliver(context.Background(), taskBody(t, 1, 2))
	before := len(e.pub.results)

	// Final run: a stale attempt is dropped, its result was already published.
	out, ack := e.deliver(context.Background(), taskBody(t, 1, 1))
	assert.Equal(t, task.OutcomeStale, out)
	assert.Equal(t, 1, ack.acks)
	assert.Len(t, e.pub.results, before)

	// Not final yet: a stale attempt is dropped too.
	e2 := newEnv(t, "", failWith(domain.CodeAIProviderUnavailable))
	_, _ = e2.deliver(context.Background(), taskBody(t, 1, 1))
	_, _ = e2.deliver(context.Background(), taskBody(t, 1, 2))
	before = len(e2.pub.results)
	out, ack = e2.deliver(context.Background(), taskBody(t, 1, 1))
	assert.Equal(t, task.OutcomeStale, out)
	assert.Equal(t, 1, ack.acks)
	assert.Len(t, e2.pub.results, before)
}

func TestHandlerPanicIsRetried(t *testing.T) {
	e := newEnv(t, "", func(context.Context) ([]domain.ResultAsset, error) { panic("boom") })
	out, ack := e.deliver(context.Background(), taskBody(t, 1, 1))
	assert.Equal(t, task.OutcomeRetried, out)
	assert.Equal(t, 1, ack.acks)
}

func TestDeadlineIsApplied(t *testing.T) {
	e := newEnv(t, "", func(ctx context.Context) ([]domain.ResultAsset, error) {
		_, ok := ctx.Deadline()
		if !ok {
			return nil, errors.New("no deadline")
		}
		return []domain.ResultAsset{asset}, nil
	})
	out, _ := e.deliver(context.Background(), taskBody(t, 1, 1))
	assert.Equal(t, task.OutcomeSucceeded, out)
}

func TestNoHandlerForTaskType(t *testing.T) {
	e := newEnv(t, "", succeed)
	raw, err := os.ReadFile(filepath.Join("..", "..", "contracts", "examples", "campaign.package.requested.json"))
	require.NoError(t, err)

	out, ack := e.deliver(context.Background(), raw)
	assert.Equal(t, task.OutcomeFailed, out)
	assert.Equal(t, 1, ack.nacks)
	assert.Equal(t, "INVALID_MESSAGE", e.pub.last(t)["error"].(map[string]any)["code"])
}

func TestStartedPublishFailureDoesNotStopTheTask(t *testing.T) {
	e := newEnv(t, "", succeed)
	e.pub.failResults = 1 // only task.started fails
	out, ack := e.deliver(context.Background(), taskBody(t, 1, 1))
	assert.Equal(t, task.OutcomeSucceeded, out)
	assert.Equal(t, 1, ack.acks)
	assert.Equal(t, []string{domain.MessageTypeSucceeded}, e.pub.messageTypes(t))
}
