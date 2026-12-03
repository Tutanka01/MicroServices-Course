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
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/llm"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/observability/logging"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/store"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/task"
)

// --- fakes ---

type published struct {
	msg   task.Message
	queue string
	delay task.RetryDelay
	// deferrals is the deferrals header of a task copy.
	deferrals int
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

func (p *fakePublisher) PublishRetry(_ context.Context, m task.Message, r task.Retry) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failRetries > 0 {
		p.failRetries--
		return errors.New("broker nack")
	}
	p.retries = append(p.retries, published{msg: m, queue: r.Queue, delay: r.Delay, deferrals: r.Deferrals})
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
	obs  *recordingObserver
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

	e := &env{log: l, pub: &fakePublisher{}, h: &countingHandler{fn: fn}, obs: &recordingObserver{}}
	e.proc = task.NewProcessor(task.Config{
		Log:                l,
		Publisher:          e.pub,
		Handlers:           map[domain.TaskType]task.Handler{domain.TaskTypeText: e.h},
		Deadlines:          map[domain.TaskType]time.Duration{domain.TaskTypeText: time.Second},
		PublishRetryBudget: 50 * time.Millisecond,
		Now:                func() time.Time { return fixedNow },
		Observer:           e.obs,
	})
	return e
}

func (e *env) deliver(ctx context.Context, body []byte) (task.Outcome, *fakeAck) {
	return e.deliverDeferred(ctx, body, 0)
}

// deliverDeferred delivers body with the given deferrals header.
func (e *env) deliverDeferred(ctx context.Context, body []byte, deferrals int) (task.Outcome, *fakeAck) {
	ack := &fakeAck{}
	return e.proc.Process(ctx, task.Delivery{Body: body, Ack: ack, Deferrals: deferrals}), ack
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

// The handler's context carries the correlation ID of the task, for the
// X-Correlation-ID header of the internal HTTP calls.
func TestHandlerContextCarriesCorrelationID(t *testing.T) {
	var got string
	e := newEnv(t, "", func(ctx context.Context) ([]domain.ResultAsset, error) {
		got = logging.CorrelationID(ctx)
		return succeed(ctx)
	})
	out, _ := e.deliver(context.Background(), taskBody(t, 1, 1))
	assert.Equal(t, task.OutcomeSucceeded, out)
	assert.Equal(t, "c0a8-41f2-job_789", got)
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

	start := time.Now()
	out, ack := e.deliver(context.Background(), body)
	assert.Equal(t, task.OutcomeRequeued, out)
	assert.Equal(t, 1, ack.requeues)
	assert.Zero(t, ack.acks, "never ack without a confirmed outcome")
	assert.GreaterOrEqual(t, time.Since(start), 50*time.Millisecond, "requeued only once the publish budget is spent")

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

// An abandoned task (shutdown grace over) is never reported as failed, even
// when its handler turns the cancellation into a task error: requeued.
func TestAbandonedTaskIsRequeuedNotFailed(t *testing.T) {
	for _, code := range []domain.Code{domain.CodeAIProviderTimeout, domain.CodeDependencyUnavailable, domain.CodeInvalidMessage} {
		t.Run(string(code), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			e := newEnv(t, "", func(context.Context) ([]domain.ResultAsset, error) {
				cancel()
				return nil, domain.NewError(code, errors.New("call cut short"))
			})
			out, ack := e.deliver(ctx, taskBody(t, 1, 1))
			assert.Equal(t, task.OutcomeRequeued, out)
			assert.Equal(t, 1, ack.requeues)
			assert.Zero(t, ack.acks+ack.nacks)
			assert.Equal(t, []string{domain.MessageTypeStarted}, e.pub.messageTypes(t), "no task.failed")
			assert.Empty(t, e.pub.retries)

			// The redelivery runs the task again.
			e.h.fn = succeed
			out, _ = e.deliver(context.Background(), taskBody(t, 1, 1))
			assert.Equal(t, task.OutcomeSucceeded, out)
		})
	}
}

// A task that succeeds just as it is abandoned: the publish is cut short, the
// delivery requeued, and the redelivery replays the recorded result once.
func TestAbandonedAfterSuccessReplaysOnce(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	e := newEnv(t, "", func(context.Context) ([]domain.ResultAsset, error) {
		cancel()
		return []domain.ResultAsset{asset}, nil
	})
	out, ack := e.deliver(ctx, taskBody(t, 1, 1))
	assert.Equal(t, task.OutcomeRequeued, out)
	assert.Equal(t, 1, ack.requeues)

	e.h.fn = succeed
	out, _ = e.deliver(context.Background(), taskBody(t, 1, 1))
	assert.Contains(t, []task.Outcome{task.OutcomeReplayed, task.OutcomeSucceeded}, out)
	succeeded := 0
	for _, mt := range e.pub.messageTypes(t) {
		if mt == domain.MessageTypeSucceeded {
			succeeded++
		}
	}
	assert.Equal(t, 1, succeeded, "one final result")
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

func failWithRetryAfter(d time.Duration) func(context.Context) ([]domain.ResultAsset, error) {
	return func(context.Context) ([]domain.ResultAsset, error) {
		te := domain.NewError(domain.CodeAIProviderRateLimited, errors.New("429"))
		te.RetryAfter = d
		return nil, te
	}
}

func TestRetryAfterSelectsALongerTier(t *testing.T) {
	e := newEnv(t, "", failWithRetryAfter(90*time.Second))
	out, _ := e.deliver(context.Background(), taskBody(t, 1, 1))
	require.Equal(t, task.OutcomeRetried, out)
	assert.Equal(t, task.RetryDelay300s, e.pub.retries[0].delay)
}

// D12: an open breaker defers the task with the same attempt, three times at
// most; then CIRCUIT_OPEN uses attempts like any retryable error.
func TestCircuitOpenDefersThenRetries(t *testing.T) {
	e := newEnv(t, "", failWith(domain.CodeCircuitOpen))
	body := taskBody(t, 1, 2)

	for n := 1; n <= task.MaxDeferrals; n++ {
		out, ack := e.deliverDeferred(context.Background(), body, n-1)
		require.Equal(t, task.OutcomeDeferred, out, "deferral %d", n)
		assert.Equal(t, 1, ack.acks)

		cp := e.pub.retries[len(e.pub.retries)-1]
		assert.Equal(t, "campaign.generation", cp.queue)
		assert.Equal(t, task.RetryDelay60s, cp.delay)
		assert.Equal(t, n, cp.deferrals)
		m := decode(t, cp.msg.Body)
		assert.InDelta(t, 2, m["attempt"], 0, "a deferral does not use an attempt")
		assert.Equal(t, cp.msg.MessageID, m["messageId"])
		body = cp.msg.Body
	}
	ids := map[string]bool{}
	for _, r := range e.pub.retries {
		ids[r.msg.MessageID] = true
	}
	assert.Len(t, ids, task.MaxDeferrals, "each copy has its own messageId")

	entry, _, err := e.log.Get(context.Background(), "task_789_linkedin_post", 1)
	require.NoError(t, err)
	assert.Equal(t, domain.StateInProgress, entry.State, "a deferral is not recorded")

	// Budget used: the 4th CIRCUIT_OPEN is a normal retry, deferrals kept.
	out, ack := e.deliverDeferred(context.Background(), body, task.MaxDeferrals)
	require.Equal(t, task.OutcomeRetried, out)
	assert.Equal(t, 1, ack.acks)
	cp := e.pub.retries[len(e.pub.retries)-1]
	assert.Equal(t, task.RetryDelay60s, cp.delay, "tier of attempt 2")
	assert.Equal(t, task.MaxDeferrals, cp.deferrals)
	assert.InDelta(t, 3, decode(t, cp.msg.Body)["attempt"], 0)

	assert.Equal(t, int32(task.MaxDeferrals+1), e.h.calls.Load())
	assert.Equal(t, []string{
		domain.MessageTypeStarted, domain.MessageTypeStarted, domain.MessageTypeStarted, domain.MessageTypeStarted,
	}, e.pub.messageTypes(t), "task.started at each processed delivery, no failed result")
}

// failingProvider always answers like a provider that is down.
type failingProvider struct{ calls atomic.Int32 }

func (p *failingProvider) Name() string { return "down" }

func (p *failingProvider) Generate(context.Context, llm.Request) (llm.Response, error) {
	p.calls.Add(1)
	return llm.Response{}, domain.NewError(domain.CodeAIProviderUnavailable, errors.New("503"))
}

// D12 with the real breaker (step 3.3): 5 provider failures open it; then a
// task is deferred without using an attempt and without calling the
// provider, 3 times; the 4th CIRCUIT_OPEN uses an attempt.
func TestOpenBreakerDefersTasks(t *testing.T) {
	provider := &failingProvider{}
	breaker := llm.NewBreaker(provider, llm.BreakerConfig{OpenDuration: time.Hour})
	e := newEnv(t, "", func(ctx context.Context) ([]domain.ResultAsset, error) {
		_, err := breaker.Generate(ctx, llm.Request{})
		return nil, err
	})

	for run := 1; run <= llm.DefaultBreakerFailures; run++ {
		out, _ := e.deliver(context.Background(), taskBody(t, run, 1))
		require.Equal(t, task.OutcomeRetried, out)
	}
	require.Equal(t, llm.BreakerOpen, breaker.State())
	calls := provider.calls.Load()

	body := taskBody(t, 99, 1)
	for n := range task.MaxDeferrals {
		out, ack := e.deliverDeferred(context.Background(), body, n)
		require.Equal(t, task.OutcomeDeferred, out, "deferral %d", n+1)
		assert.Equal(t, 1, ack.acks)
		cp := e.pub.retries[len(e.pub.retries)-1]
		assert.InDelta(t, 1, decode(t, cp.msg.Body)["attempt"], 0, "same attempt")
		assert.Equal(t, task.RetryDelay60s, cp.delay)
		body = cp.msg.Body
	}
	out, _ := e.deliverDeferred(context.Background(), body, task.MaxDeferrals)
	require.Equal(t, task.OutcomeRetried, out, "the 4th CIRCUIT_OPEN counts as a failure")
	assert.InDelta(t, 2, decode(t, e.pub.retries[len(e.pub.retries)-1].msg.Body)["attempt"], 0)
	assert.Equal(t, calls, provider.calls.Load(), "the provider is not called while the breaker is open")
}

func TestCircuitOpenOnLastAttemptWithoutBudgetFails(t *testing.T) {
	e := newEnv(t, "", failWith(domain.CodeCircuitOpen))
	out, ack := e.deliverDeferred(context.Background(), taskBody(t, 1, domain.MaxAttempts), task.MaxDeferrals)
	assert.Equal(t, task.OutcomeFailed, out)
	assert.Equal(t, 1, ack.nacks)
	errObj := e.pub.last(t)["error"].(map[string]any)
	assert.Equal(t, "CIRCUIT_OPEN", errObj["code"])
	assert.Equal(t, true, errObj["retriesExhausted"])
}

func TestDeferralPublishFailureRequeues(t *testing.T) {
	e := newEnv(t, "", failWith(domain.CodeCircuitOpen))
	e.pub.failRetries = 1000
	out, ack := e.deliver(context.Background(), taskBody(t, 1, 1))
	assert.Equal(t, task.OutcomeRequeued, out)
	assert.Equal(t, 1, ack.requeues)
	assert.Zero(t, ack.acks)
}

// Deferred copies come back as deliveries of the same attempt: they must not
// be taken for a poison message.
func TestPoisonLimitCountsDeferrals(t *testing.T) {
	e := newEnv(t, "", failWith(domain.CodeCircuitOpen))
	body := taskBody(t, 1, 1)
	for n := range task.MaxDeferrals {
		out, _ := e.deliverDeferred(context.Background(), body, n)
		require.Equal(t, task.OutcomeDeferred, out)
	}
	// 4th delivery of attempt 1, the third deferred copy: not poison.
	e.h.fn = succeed
	out, _ := e.deliverDeferred(context.Background(), body, task.MaxDeferrals)
	assert.Equal(t, task.OutcomeSucceeded, out)
}

// abandon delivers body n times with the given deferrals header, each
// delivery abandoned mid-task (crash or stop): no outcome.
func (e *env) abandon(t *testing.T, body []byte, deferrals, n int) {
	t.Helper()
	for range n {
		ctx, cancel := context.WithCancel(context.Background())
		e.h.fn = func(ctx context.Context) ([]domain.ResultAsset, error) {
			cancel()
			<-ctx.Done()
			return nil, ctx.Err()
		}
		out, _ := e.deliverDeferred(ctx, body, deferrals)
		require.Equal(t, task.OutcomeRequeued, out)
	}
}

// The deferrals header does not raise the poison limit: only deliveries
// without an outcome count, whatever the header says.
func TestPoisonLimitIgnoresTheDeferralsHeader(t *testing.T) {
	e := newEnv(t, "", nil)
	body := taskBody(t, 1, 1)
	e.abandon(t, body, task.MaxDeferrals, task.DefaultMaxDeliveries)

	out, ack := e.deliverDeferred(context.Background(), body, task.MaxDeferrals)
	assert.Equal(t, task.OutcomeFailed, out)
	assert.Equal(t, 1, ack.nacks)
	assert.Equal(t, int32(task.DefaultMaxDeliveries), e.h.calls.Load(), "the handler is not called again")
}

// Step 3.1 known limit, settled: deferrals of attempt 1 travel with the retry
// copy (the budget is per run) but do not loosen the poison limit of attempt 2.
func TestDeferralsOfAnEarlierAttemptKeepThePoisonLimit(t *testing.T) {
	e := newEnv(t, "", failWith(domain.CodeCircuitOpen))
	body := taskBody(t, 1, 1)
	for n := range task.MaxDeferrals {
		out, _ := e.deliverDeferred(context.Background(), body, n)
		require.Equal(t, task.OutcomeDeferred, out)
	}
	e.h.fn = failWith(domain.CodeAIProviderUnavailable)
	out, _ := e.deliverDeferred(context.Background(), body, task.MaxDeferrals)
	require.Equal(t, task.OutcomeRetried, out)
	next := e.pub.retries[len(e.pub.retries)-1]
	require.Equal(t, task.MaxDeferrals, next.deferrals)

	e.abandon(t, next.msg.Body, next.deferrals, task.DefaultMaxDeliveries)
	out, ack := e.deliverDeferred(context.Background(), next.msg.Body, next.deferrals)
	assert.Equal(t, task.OutcomeFailed, out, "poison after %d deliveries of attempt 2", task.DefaultMaxDeliveries)
	assert.Equal(t, 1, ack.nacks)
}

// A deferred delivery is an outcome: it is taken off the poison count.
func TestDeferredDeliveriesAreNotCounted(t *testing.T) {
	e := newEnv(t, "", failWith(domain.CodeCircuitOpen))
	body := taskBody(t, 1, 1)
	out, _ := e.deliver(context.Background(), body)
	require.Equal(t, task.OutcomeDeferred, out)
	entry, _, err := e.log.Get(context.Background(), "task_789_linkedin_post", 1)
	require.NoError(t, err)
	assert.Zero(t, entry.Deliveries)
	assert.Equal(t, domain.StateInProgress, entry.State)
}

// A replayed retry (task log RETRY_SCHEDULED) keeps the deferrals of the delivery.
func TestRetryRepublishKeepsDeferrals(t *testing.T) {
	e := newEnv(t, "", failWith(domain.CodeAIProviderUnavailable))
	body := taskBody(t, 1, 1)
	e.pub.failRetries = 1000
	out, _ := e.deliverDeferred(context.Background(), body, 2)
	require.Equal(t, task.OutcomeRequeued, out)

	e.pub.failRetries = 0
	out, _ = e.deliverDeferred(context.Background(), body, 2)
	require.Equal(t, task.OutcomeRetried, out)
	assert.Equal(t, 2, e.pub.retries[0].deferrals)
	assert.Equal(t, task.RetryDelay10s, e.pub.retries[0].delay)
}

// --- observer ---

type observed struct {
	call     string
	taskType domain.TaskType
	outcome  string
	code     domain.Code
}

type recordingObserver struct {
	mu    sync.Mutex
	calls []observed
	// ended lists the attempts reported by TaskEnded; publishFailures counts
	// PublishFailed by kind. They are kept out of calls.
	ended           []int
	publishFailures map[string]int
	waits           []time.Duration
}

func (o *recordingObserver) TaskWaited(_ domain.TaskType, d time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.waits = append(o.waits, d)
}

func (o *recordingObserver) TaskEnded(_ domain.TaskType, attempt int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ended = append(o.ended, attempt)
}

func (o *recordingObserver) PublishFailed(kind string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.publishFailures == nil {
		o.publishFailures = map[string]int{}
	}
	o.publishFailures[kind]++
}

func (o *recordingObserver) add(c observed) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.calls = append(o.calls, c)
}

func (o *recordingObserver) HandlerStarted(tt domain.TaskType) {
	o.add(observed{call: "started", taskType: tt})
}

func (o *recordingObserver) HandlerFinished(tt domain.TaskType, _ time.Duration) {
	o.add(observed{call: "finished", taskType: tt})
}

func (o *recordingObserver) DeliveryDone(tt domain.TaskType, outcome string, code domain.Code) {
	o.add(observed{call: "done", taskType: tt, outcome: outcome, code: code})
}

// take returns the calls recorded so far and forgets them.
func (o *recordingObserver) take() []observed {
	o.mu.Lock()
	defer o.mu.Unlock()
	calls := o.calls
	o.calls = nil
	return calls
}

func TestObserver(t *testing.T) {
	text := domain.TaskTypeText
	started := observed{call: "started", taskType: text}
	finished := observed{call: "finished", taskType: text}
	done := func(tt domain.TaskType, out task.Outcome, code domain.Code) observed {
		return observed{call: "done", taskType: tt, outcome: string(out), code: code}
	}

	t.Run("success then replay", func(t *testing.T) {
		e := newEnv(t, "", succeed)
		body := taskBody(t, 1, 1)
		e.deliver(context.Background(), body)
		assert.Equal(t, []observed{started, finished, done(text, task.OutcomeSucceeded, "")}, e.obs.take())

		e.deliver(context.Background(), body)
		assert.Equal(t, []observed{done(text, task.OutcomeReplayed, "")}, e.obs.take(), "no handler on a replay")
	})
	t.Run("permanent failure", func(t *testing.T) {
		e := newEnv(t, "", failWith(domain.CodeTenantMismatch))
		e.deliver(context.Background(), taskBody(t, 1, 1))
		assert.Equal(t, []observed{started, finished, done(text, task.OutcomeFailed, domain.CodeTenantMismatch)}, e.obs.take())
	})
	t.Run("retry and deferral", func(t *testing.T) {
		e := newEnv(t, "", failWith(domain.CodeCircuitOpen))
		e.deliver(context.Background(), taskBody(t, 1, 1))
		assert.Equal(t, []observed{started, finished, done(text, task.OutcomeDeferred, domain.CodeCircuitOpen)}, e.obs.take())

		e.h.fn = failWith(domain.CodeAIProviderTimeout)
		e.deliver(context.Background(), taskBody(t, 1, 1))
		assert.Equal(t, []observed{started, finished, done(text, task.OutcomeRetried, domain.CodeAIProviderTimeout)}, e.obs.take())
	})
	t.Run("handler panic", func(t *testing.T) {
		e := newEnv(t, "", func(context.Context) ([]domain.ResultAsset, error) { panic("boom") })
		e.deliver(context.Background(), taskBody(t, 1, 1))
		assert.Equal(t, []observed{started, finished, done(text, task.OutcomeRetried, domain.CodeInternalError)}, e.obs.take())
	})
	t.Run("cancelled task", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		e := newEnv(t, "", func(context.Context) ([]domain.ResultAsset, error) {
			cancel()
			return nil, context.Canceled
		})
		e.deliver(ctx, taskBody(t, 1, 1))
		assert.Equal(t, []observed{started, finished, done(text, task.OutcomeRequeued, "")}, e.obs.take())
	})
	t.Run("malformed message", func(t *testing.T) {
		e := newEnv(t, "", succeed)
		e.deliver(context.Background(), []byte("not json"))
		assert.Equal(t, []observed{done("", task.OutcomeDeadLettered, "")}, e.obs.take())
	})
	t.Run("task type without handler", func(t *testing.T) {
		e := newEnv(t, "", succeed)
		raw, err := os.ReadFile(filepath.Join("..", "..", "contracts", "examples", "campaign.package.requested.json"))
		require.NoError(t, err)
		e.deliver(context.Background(), raw)
		assert.Equal(t, []observed{done(domain.TaskTypePackaging, task.OutcomeFailed, domain.CodeInvalidMessage)}, e.obs.take())
	})
	t.Run("unknown task type is not a label", func(t *testing.T) {
		e := newEnv(t, "", succeed)
		m := decode(t, taskBody(t, 1, 1))
		m["taskType"] = "SOMETHING_ELSE"
		body, err := json.Marshal(m)
		require.NoError(t, err)
		e.deliver(context.Background(), body)
		assert.Equal(t, []observed{done("", task.OutcomeFailed, domain.CodeInvalidMessage)}, e.obs.take())
	})
	t.Run("poison message", func(t *testing.T) {
		e := newEnv(t, "", nil)
		body := taskBody(t, 1, 1)
		for range task.DefaultMaxDeliveries {
			ctx, cancel := context.WithCancel(context.Background())
			e.h.fn = func(context.Context) ([]domain.ResultAsset, error) { cancel(); return nil, context.Canceled }
			e.deliver(ctx, body)
		}
		e.obs.take()
		e.deliver(context.Background(), body)
		assert.Equal(t, []observed{done(text, task.OutcomeFailed, domain.CodeInternalError)}, e.obs.take())
	})
}

// TaskEnded reports the attempt of each new final outcome, never a replay;
// PublishFailed counts each publish the broker refused, by kind.
func TestObserverAttemptsAndPublishFailures(t *testing.T) {
	e := newEnv(t, "", failWith(domain.CodeAIProviderUnavailable))
	_, _ = e.deliver(context.Background(), taskBody(t, 1, 3))
	assert.Empty(t, e.obs.ended, "a retry does not end the run")

	body := taskBody(t, 1, domain.MaxAttempts)
	_, _ = e.deliver(context.Background(), body)
	_, _ = e.deliver(context.Background(), body) // replay
	assert.Equal(t, []int{domain.MaxAttempts}, e.obs.ended)

	e2 := newEnv(t, "", failWith(domain.CodeAIProviderTimeout))
	e2.pub.failResults, e2.pub.failRetries = 1, 1000
	out, _ := e2.deliver(context.Background(), taskBody(t, 1, 1))
	require.Equal(t, task.OutcomeRequeued, out)
	assert.Equal(t, 1, e2.obs.publishFailures[task.PublishStarted])
	assert.Positive(t, e2.obs.publishFailures[task.PublishRetry])
	assert.Zero(t, e2.obs.publishFailures[task.PublishResult])
}

// A panic in the protocol itself (here: a nil Acknowledger) still reports the
// delivery once, as requeued (the caller recovers and requeues it).
func TestObserverOnProtocolPanic(t *testing.T) {
	e := newEnv(t, "", succeed)
	require.Panics(t, func() {
		e.proc.Process(context.Background(), task.Delivery{Body: []byte("not json")})
	})
	assert.Equal(t, []observed{{call: "done", outcome: string(task.OutcomeRequeued)}}, e.obs.take())
}

// gw_task_queue_wait_seconds: only the first attempt of a task taken from its
// queue for the first time counts; a retry or a deferral copy waited on purpose.
func TestQueueWait(t *testing.T) {
	published := fixedNow.Add(-1500 * time.Millisecond)
	tests := []struct {
		name      string
		attempt   int
		deferrals int
		at        time.Time
		want      []time.Duration
	}{
		{"first attempt", 1, 0, published, []time.Duration{1500 * time.Millisecond}},
		{"publisher clock ahead", 1, 0, fixedNow.Add(time.Second), []time.Duration{0}},
		{"no timestamp or redelivered", 1, 0, time.Time{}, nil},
		{"retry copy", 2, 0, published, nil},
		{"deferred copy", 1, 1, published, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t, "", succeed)
			e.proc.Process(context.Background(), task.Delivery{
				Body: taskBody(t, 1, tt.attempt), Ack: &fakeAck{}, Deferrals: tt.deferrals, PublishedAt: tt.at,
			})
			assert.Equal(t, tt.want, e.obs.waits)
		})
	}
	t.Run("malformed message", func(t *testing.T) {
		e := newEnv(t, "", succeed)
		e.proc.Process(context.Background(), task.Delivery{Body: []byte("not json"), Ack: &fakeAck{}, PublishedAt: published})
		assert.Empty(t, e.obs.waits)
	})
}
