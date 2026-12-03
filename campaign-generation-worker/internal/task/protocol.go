// Package task runs the tasks: the processing protocol shared by every task
// type (docs/design.md §5.1) and, later, the text and packaging handlers.
//
// It declares the interfaces it consumes (TaskLog, Publisher, Handler); the
// messaging and store packages implement them.
package task

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/observability/logging"
)

// TaskLog records the progress of each task run (implemented by store.TaskLog).
type TaskLog interface {
	BeginDelivery(ctx context.Context, e domain.Envelope) (domain.LogEntry, error)
	Get(ctx context.Context, taskID string, run int) (domain.LogEntry, bool, error)
	RecordFinal(ctx context.Context, taskID string, run, attempt int, state domain.TaskState, result []byte) error
	RecordRetryScheduled(ctx context.Context, taskID string, run, attempt int) error
	RecordDeferral(ctx context.Context, taskID string, run, attempt int) error
	MarkRetryPublished(ctx context.Context, taskID string, run, attempt int) error
}

// Message is an outgoing message.
type Message struct {
	MessageID     string
	CorrelationID string
	Body          []byte
}

// RetryDelay is the value of the retry-delay header; it selects the retry
// queue (docs/design.md §5.2).
type RetryDelay string

// Retry delays, one per retry.
const (
	RetryDelay10s  RetryDelay = "10s"
	RetryDelay60s  RetryDelay = "60s"
	RetryDelay300s RetryDelay = "300s"
)

// HeaderDeferrals is the AMQP header that counts the breaker deferrals of a
// task run (D12). It is set on every copy of the task the worker publishes.
// It only holds the deferral budget: the poison limit ignores it (the task
// log takes deferred deliveries off its count).
const HeaderDeferrals = "deferrals"

// Retry says where a task copy goes and what travels with it besides the body.
type Retry struct {
	// Queue is the task queue the copy goes back to after Delay.
	Queue string
	Delay RetryDelay
	// Deferrals is the value of the HeaderDeferrals header of the copy.
	Deferrals int
}

// Publisher publishes with broker confirmation: a nil error means the broker
// confirmed the message.
type Publisher interface {
	// PublishResult publishes on campaign.results.
	PublishResult(ctx context.Context, m Message) error
	// PublishRetry publishes a task copy to the campaign.retry exchange, with
	// the retry-delay header r.Delay and the deferrals header r.Deferrals; after
	// the delay it goes back to r.Queue.
	PublishRetry(ctx context.Context, m Message, r Retry) error
}

// Acknowledger settles a delivery with the broker.
type Acknowledger interface {
	Ack() error
	Nack(requeue bool) error
}

// Delivery is one task message received from the broker.
type Delivery struct {
	Body []byte
	Ack  Acknowledger
	// Deferrals is the value of the HeaderDeferrals header (ParseDeferrals);
	// 0 when the header is absent.
	Deferrals int
	// PublishedAt is the AMQP timestamp of a first delivery; zero when the
	// publisher did not set it or when the broker redelivers the message (the
	// wait would then include an earlier processing).
	PublishedAt time.Time
}

// ParseDeferrals reads the value of the HeaderDeferrals header. The worker
// writes it as a decimal string; integers are accepted too. A missing or
// invalid value is 0; the result is capped at MaxDeferrals.
func ParseDeferrals(v any) int {
	var n int64
	switch v := v.(type) {
	case string:
		n, _ = strconv.ParseInt(v, 10, 64)
	case int:
		n = int64(v)
	case int8:
		n = int64(v)
	case int16:
		n = int64(v)
	case int32:
		n = int64(v)
	case int64:
		n = v
	}
	return int(min(max(n, 0), MaxDeferrals))
}

// Handler does the work of one task type. It decodes and validates the body
// itself; its errors are mapped with domain.AsTaskError. It must return
// context.Canceled (wrapped or not) when ctx is cancelled, so that the task is
// requeued instead of failed.
type Handler interface {
	Handle(ctx context.Context, body []byte) ([]domain.ResultAsset, error)
}

// HandlerFunc adapts a function to Handler.
type HandlerFunc func(ctx context.Context, body []byte) ([]domain.ResultAsset, error)

// Handle implements Handler.
func (f HandlerFunc) Handle(ctx context.Context, body []byte) ([]domain.ResultAsset, error) {
	return f(ctx, body)
}

// Queues the task types are consumed from; a retry copy goes back there.
var taskQueues = map[domain.TaskType]string{
	domain.TaskTypeText:      "campaign.generation",
	domain.TaskTypePackaging: "campaign.package",
}

// Outcome says how a delivery was settled (logs, metrics, tests).
type Outcome string

// Outcomes of Process.
const (
	OutcomeSucceeded    Outcome = "succeeded"     // result published, acked
	OutcomeRetried      Outcome = "retried"       // retry copy published, acked
	OutcomeDeferred     Outcome = "deferred"      // breaker open: copy with the same attempt published, acked
	OutcomeFailed       Outcome = "failed"        // failed result published, dead-lettered
	OutcomeReplayed     Outcome = "replayed"      // final result published again, settled as before
	OutcomeStale        Outcome = "stale"         // older attempt than the task log, acked and dropped
	OutcomeRequeued     Outcome = "requeued"      // not settled: nacked with requeue
	OutcomeDeadLettered Outcome = "dead_lettered" // malformed, no result possible
)

// Defaults of Config.
const (
	DefaultMaxDeliveries      = 3
	DefaultPublishRetryBudget = 30 * time.Second
	startedPublishTimeout     = 5 * time.Second
)

// Config configures a Processor.
type Config struct {
	Log       TaskLog
	Publisher Publisher
	Handlers  map[domain.TaskType]Handler
	// Deadlines bound one attempt of each task type (config.TextTaskDeadline…).
	Deadlines map[domain.TaskType]time.Duration
	Logger    *slog.Logger
	// MaxDeliveries is how many times an attempt may be delivered without an
	// outcome before it is treated as a poison message.
	MaxDeliveries int
	// PublishRetryBudget bounds the in-process retries of a failed publish.
	PublishRetryBudget time.Duration
	// Now replaces time.Now (tests).
	Now func() time.Time
	// Observer is told what happens to deliveries (metrics). Nil means none.
	Observer Observer
}

// Processor applies the processing protocol to each delivery:
// record the outcome → publish it (confirmed) → settle the delivery.
type Processor struct{ cfg Config }

// NewProcessor returns a Processor; zero fields of cfg take their default.
func NewProcessor(cfg Config) *Processor {
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.MaxDeliveries <= 0 {
		cfg.MaxDeliveries = DefaultMaxDeliveries
	}
	if cfg.PublishRetryBudget <= 0 {
		cfg.PublishRetryBudget = DefaultPublishRetryBudget
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Observer == nil {
		cfg.Observer = nopObserver{}
	}
	return &Processor{cfg: cfg}
}

// Process handles one delivery and settles it. ctx is the task context: it is
// cancelled only to abandon the task (shutdown grace over). The delivery is
// then requeued: a failure seen after the cancellation is never published,
// and a publish cut short by it is not acked (the task log replays it).
func (p *Processor) Process(ctx context.Context, d Delivery) Outcome {
	var rep report
	out := OutcomeRequeued // if process panics, the caller requeues the delivery
	defer func() { p.cfg.Observer.DeliveryDone(rep.taskType, string(out), rep.code) }()
	out = p.process(ctx, d, &rep)
	return out
}

// report collects what the Observer is told about a delivery.
type report struct {
	taskType domain.TaskType
	code     domain.Code
}

func (p *Processor) process(ctx context.Context, d Delivery, rep *report) Outcome {
	e, err := domain.DecodeEnvelope(d.Body)
	if err != nil {
		// No IDs to report a result with: straight to the dead-letter queue.
		p.cfg.Logger.Error("malformed task message", logging.Event("dead_lettered"), logging.Err(err))
		p.settle(d, false, false)
		return OutcomeDeadLettered
	}
	log := p.cfg.Logger.With(
		slog.String(logging.KeyCorrelationID, e.CorrelationID),
		slog.String(logging.KeyCompanyID, e.CompanyID),
		slog.String(logging.KeyJobID, e.JobID),
		slog.String(logging.KeyTaskID, e.TaskID),
		slog.String(logging.KeyMessageID, e.MessageID),
		slog.Int(logging.KeyAttempt, e.Attempt),
		slog.Int("run", e.Run),
	)
	ctx = logging.WithCorrelationID(logging.WithLogger(ctx, log), e.CorrelationID)
	log.Info("task received", logging.Event("task_received"))
	if _, known := taskQueues[e.TaskType]; known {
		rep.taskType = e.TaskType
	}
	deferrals := min(max(d.Deferrals, 0), MaxDeferrals)
	if rep.taskType != "" && e.Attempt == 1 && deferrals == 0 && !d.PublishedAt.IsZero() {
		// A retry or a deferral copy waited in a retry queue on purpose: only
		// the first attempt measures the queue (alert "task waits > 5 min").
		p.cfg.Observer.TaskWaited(e.TaskType, max(p.cfg.Now().Sub(d.PublishedAt), 0))
	}

	entry, err := p.cfg.Log.BeginDelivery(ctx, e)
	if err != nil {
		log.Error("task log unavailable", logging.Err(err))
		p.settle(d, false, true)
		return OutcomeRequeued
	}

	switch {
	case entry.Attempt > e.Attempt:
		log.Warn("stale attempt dropped", slog.Int("currentAttempt", entry.Attempt))
		p.settle(d, true, false)
		return OutcomeStale
	case entry.State.Final():
		return p.replay(ctx, d, entry)
	case entry.State == domain.StateRetryScheduled:
		// The error of the attempt is gone: the copy waits the attempt's tier.
		return p.publishRetry(ctx, d, e, retryDelay(e.Attempt, 0), deferrals, entry.RetryPublished)
	// A delivery that ended with a deferral is not counted (RecordDeferral):
	// only deliveries left without an outcome bring the attempt closer to it.
	case entry.Deliveries > p.cfg.MaxDeliveries:
		log.Error("poison message: too many deliveries without an outcome",
			logging.Event("poison_message"), slog.Int("deliveries", entry.Deliveries))
		te := domain.NewError(domain.CodeInternalError, fmt.Errorf("attempt delivered %d times without an outcome", entry.Deliveries))
		te.Retryable = false
		rep.code = te.Code
		return p.finish(ctx, d, e, domain.NewFailed(e, te, p.cfg.Now()))
	}

	p.publishStarted(ctx, e)
	start := p.cfg.Now()
	assets, err := p.run(ctx, e, d.Body)
	log = log.With(slog.Int64(logging.KeyDurationMs, p.cfg.Now().Sub(start).Milliseconds()))
	ctx = logging.WithLogger(ctx, log)

	// The task was abandoned (shutdown grace over): whatever the handler
	// returned, its error may come from the cancellation (a call cut short),
	// so it is never reported. The delivery goes back to the queue (step 3.5).
	if err != nil && ctx.Err() != nil {
		log.Warn("task abandoned, requeued", logging.Err(err))
		p.settle(d, false, true)
		return OutcomeRequeued
	}
	if err == nil {
		return p.finish(ctx, d, e, domain.NewSucceeded(e, assets, p.cfg.Now()))
	}

	act := decide(err, e.Attempt, deferrals)
	rep.code = act.err.Code
	switch act.kind {
	case actionDefer:
		log.Warn("provider paused, task deferred", logging.Event("task_deferred"),
			slog.String("code", string(act.err.Code)), slog.Int("deferrals", deferrals+1), logging.Err(act.err))
		return p.publishDeferral(ctx, d, e, deferrals)
	case actionRetry:
		log.Warn("attempt failed, retry scheduled", logging.Event("retry_scheduled"),
			slog.String("code", string(act.err.Code)), slog.String("delay", string(act.delay)), logging.Err(act.err))
		if err := p.cfg.Log.RecordRetryScheduled(ctx, e.TaskID, e.Run, e.Attempt); err != nil {
			return p.recordFailed(ctx, d, e, err)
		}
		return p.publishRetry(ctx, d, e, act.delay, deferrals, false)
	default:
		if act.exhausted {
			log.Warn("last attempt failed, retries exhausted", slog.String("code", string(act.err.Code)), logging.Err(act.err))
		}
		return p.finish(ctx, d, e, domain.NewFailed(e, act.err, p.cfg.Now()))
	}
}

// run calls the handler under the attempt deadline and turns a panic into an
// INTERNAL_ERROR.
func (p *Processor) run(ctx context.Context, e domain.Envelope, body []byte) (assets []domain.ResultAsset, err error) {
	h, ok := p.cfg.Handlers[e.TaskType]
	if !ok {
		return nil, domain.NewError(domain.CodeInvalidMessage, fmt.Errorf("no handler for task type %.32q", e.TaskType))
	}
	if d := p.cfg.Deadlines[e.TaskType]; d > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}
	defer func() {
		if r := recover(); r != nil {
			assets, err = nil, domain.NewError(domain.CodeInternalError, fmt.Errorf("handler panic: %v", r))
		}
	}()
	p.cfg.Observer.HandlerStarted(e.TaskType)
	start := p.cfg.Now()
	defer func() { p.cfg.Observer.HandlerFinished(e.TaskType, p.cfg.Now().Sub(start)) }()
	return h.Handle(ctx, body)
}

// finish records the final result, publishes it and settles the delivery:
// ack for a success, dead-letter for a failure.
func (p *Processor) finish(ctx context.Context, d Delivery, e domain.Envelope, r domain.Result) Outcome {
	log := logging.FromContext(ctx)
	body, err := json.Marshal(r)
	if err != nil {
		log.Error("cannot encode result", logging.Err(err))
		p.settle(d, false, true)
		return OutcomeRequeued
	}
	state := domain.StateSucceeded
	if r.MessageType == domain.MessageTypeFailed {
		state = domain.StateFailedFinal
	}
	if err := p.cfg.Log.RecordFinal(ctx, e.TaskID, e.Run, e.Attempt, state, body); err != nil {
		return p.recordFailed(ctx, d, e, err)
	}
	p.cfg.Observer.TaskEnded(e.TaskType, e.Attempt)

	if !p.publishResult(ctx, e, r.MessageID, body) {
		p.settle(d, false, true)
		return OutcomeRequeued
	}
	if state == domain.StateSucceeded {
		log.Info("task succeeded", logging.Event("task_succeeded"))
		p.settle(d, true, false)
		return OutcomeSucceeded
	}
	log.Warn("task failed", logging.Event("task_failed"), slog.String("code", string(r.Error.Code)))
	p.settle(d, false, false)
	return OutcomeFailed
}

// recordFailed handles an error while recording an outcome. On a conflict,
// another delivery got there first: its outcome wins.
func (p *Processor) recordFailed(ctx context.Context, d Delivery, e domain.Envelope, err error) Outcome {
	log := logging.FromContext(ctx)
	if !errors.Is(err, domain.ErrLogConflict) {
		log.Error("cannot record task outcome, requeued", logging.Err(err))
		p.settle(d, false, true)
		return OutcomeRequeued
	}
	entry, found, gerr := p.cfg.Log.Get(ctx, e.TaskID, e.Run)
	switch {
	case gerr != nil:
		log.Error("cannot read task log after a conflict, requeued", logging.Err(gerr))
		p.settle(d, false, true)
		return OutcomeRequeued
	case found && entry.State.Final():
		return p.replay(ctx, d, entry)
	default:
		log.Warn("task moved on during the attempt, delivery dropped")
		p.settle(d, true, false)
		return OutcomeStale
	}
}

// replay publishes the stored final result again and settles the delivery
// the way the first one was settled.
func (p *Processor) replay(ctx context.Context, d Delivery, entry domain.LogEntry) Outcome {
	log := logging.FromContext(ctx)
	var head struct {
		MessageID     string `json:"messageId"`
		CorrelationID string `json:"correlationId"`
	}
	if err := json.Unmarshal(entry.Result, &head); err != nil {
		log.Error("stored result unreadable, requeued", logging.Err(err))
		p.settle(d, false, true)
		return OutcomeRequeued
	}
	m := Message{MessageID: head.MessageID, CorrelationID: head.CorrelationID, Body: entry.Result}
	if !p.publishWithRetry(ctx, PublishResult, func(ctx context.Context) error { return p.cfg.Publisher.PublishResult(ctx, m) }) {
		p.settle(d, false, true)
		return OutcomeRequeued
	}
	log.Info("final result published again", slog.String("state", string(entry.State)))
	p.settle(d, entry.State == domain.StateSucceeded, false)
	return OutcomeReplayed
}

// publishRetry publishes the copy of the task for the next attempt (unless it
// is already confirmed), records it and acks the delivery.
func (p *Processor) publishRetry(ctx context.Context, d Delivery, e domain.Envelope, delay RetryDelay, deferrals int, alreadyPublished bool) Outcome {
	if !alreadyPublished {
		next := e.Attempt + 1
		id := domain.ResultMessageID(e.TaskID, e.Run, next, "campaign.task.retry")
		if !p.publishCopy(ctx, d, e, next, id, Retry{Queue: taskQueues[e.TaskType], Delay: delay, Deferrals: deferrals}) {
			p.settle(d, false, true)
			return OutcomeRequeued
		}
		if err := p.cfg.Log.MarkRetryPublished(ctx, e.TaskID, e.Run, e.Attempt); err != nil {
			// The copy is out: at worst a redelivery publishes it again, and the
			// next attempt is then delivered twice (the task log replays it).
			logging.FromContext(ctx).Warn("cannot mark retry as published", logging.Err(err))
		}
	}
	p.settle(d, true, false)
	return OutcomeRetried
}

// publishDeferral publishes a copy of the task with the same attempt and one
// more deferral, then acks the delivery (D12). The state of the run does not
// change (a RETRY_SCHEDULED state would make the deferred copy look like a
// handled redelivery): only the delivery is taken off the poison count. If
// the delivery comes back before the ack, the attempt simply runs again.
func (p *Processor) publishDeferral(ctx context.Context, d Delivery, e domain.Envelope, deferrals int) Outcome {
	next := deferrals + 1
	id := domain.ResultMessageID(e.TaskID, e.Run, e.Attempt, fmt.Sprintf("campaign.task.deferral.%d", next))
	if !p.publishCopy(ctx, d, e, e.Attempt, id, Retry{Queue: taskQueues[e.TaskType], Delay: deferDelay, Deferrals: next}) {
		p.settle(d, false, true)
		return OutcomeRequeued
	}
	if err := p.cfg.Log.RecordDeferral(ctx, e.TaskID, e.Run, e.Attempt); err != nil {
		// The copy is out: at worst this delivery counts towards the poison limit.
		logging.FromContext(ctx).Warn("cannot record deferral", logging.Err(err))
	}
	p.settle(d, true, false)
	return OutcomeDeferred
}

// publishCopy publishes a copy of the delivered task with the given attempt
// and messageId to the retry exchange. It reports whether the broker confirmed it.
func (p *Processor) publishCopy(ctx context.Context, d Delivery, e domain.Envelope, attempt int, id string, r Retry) bool {
	m, err := taskCopy(d.Body, e, attempt, id)
	if err != nil {
		logging.FromContext(ctx).Error("cannot build task copy", logging.Err(err))
		return false
	}
	return p.publishWithRetry(ctx, PublishRetry, func(ctx context.Context) error {
		return p.cfg.Publisher.PublishRetry(ctx, m, r)
	})
}

// taskCopy returns the task message with the given attempt and messageId. The
// rest of the body, unknown fields included, is kept.
func taskCopy(body []byte, e domain.Envelope, attempt int, id string) (Message, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return Message{}, err
	}
	fields["attempt"] = json.RawMessage(strconv.Itoa(attempt))
	idJSON, err := json.Marshal(id)
	if err != nil {
		return Message{}, err
	}
	fields["messageId"] = idJSON
	out, err := json.Marshal(fields)
	if err != nil {
		return Message{}, err
	}
	return Message{MessageID: id, CorrelationID: e.CorrelationID, Body: out}, nil
}

// publishStarted publishes task.started. It is best effort: a failure is
// logged and the task goes on (the campaign manager's watchdog covers it).
func (p *Processor) publishStarted(ctx context.Context, e domain.Envelope) {
	r := domain.NewStarted(e, p.cfg.Now())
	body, err := json.Marshal(r)
	if err == nil {
		pctx, cancel := context.WithTimeout(ctx, startedPublishTimeout)
		defer cancel()
		err = p.cfg.Publisher.PublishResult(pctx, Message{MessageID: r.MessageID, CorrelationID: e.CorrelationID, Body: body})
	}
	if err != nil {
		p.cfg.Observer.PublishFailed(PublishStarted)
		logging.FromContext(ctx).Warn("cannot publish task.started", logging.Event("publish_failed"), logging.Err(err))
		return
	}
	logging.FromContext(ctx).Info("task started", logging.Event("task_started"))
}

func (p *Processor) publishResult(ctx context.Context, e domain.Envelope, id string, body []byte) bool {
	m := Message{MessageID: id, CorrelationID: e.CorrelationID, Body: body}
	return p.publishWithRetry(ctx, PublishResult, func(ctx context.Context) error { return p.cfg.Publisher.PublishResult(ctx, m) })
}

// publishWithRetry retries publish with backoff for at most PublishRetryBudget
// (§4.1 step 6: nack from the broker, confirm timeout, unroutable message,
// closed channel, full queue with reject-publish). It reports whether the
// broker confirmed the message.
//
// When it gives up, the caller requeues the delivery: it is never acked
// without a confirmed outcome. The budget spent here is also the wait before
// that requeue, so a broker that keeps refusing costs one redelivery per
// budget, not a busy loop. The task log makes the redelivery cheap: a
// recorded final result or retry is published again without running the task.
func (p *Processor) publishWithRetry(ctx context.Context, kind string, publish func(context.Context) error) bool {
	ctx, cancel := context.WithTimeout(ctx, p.cfg.PublishRetryBudget)
	defer cancel()
	backoff := 100 * time.Millisecond
	for {
		err := publish(ctx)
		if err == nil {
			return true
		}
		p.cfg.Observer.PublishFailed(kind)
		logging.FromContext(ctx).Warn("publish failed", logging.Event("publish_failed"),
			slog.String("kind", kind), logging.Err(err))
		t := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			t.Stop()
			return false
		case <-t.C:
		}
		backoff = min(2*backoff, 5*time.Second)
	}
}

// settle acks or nacks the delivery. A failure is only logged: the broker
// redelivers an unsettled message, and the task log makes that safe.
func (p *Processor) settle(d Delivery, ack, requeue bool) {
	var err error
	if ack {
		err = d.Ack.Ack()
	} else {
		err = d.Ack.Nack(requeue)
	}
	if err != nil {
		p.cfg.Logger.Warn("cannot settle delivery", slog.Bool("ack", ack), logging.Err(err))
	}
}
