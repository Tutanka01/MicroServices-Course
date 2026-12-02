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

// Publisher publishes with broker confirmation: a nil error means the broker
// confirmed the message.
type Publisher interface {
	// PublishResult publishes on campaign.results.
	PublishResult(ctx context.Context, m Message) error
	// PublishRetry publishes a task copy to the campaign.retry exchange; after
	// delay it goes back to queue.
	PublishRetry(ctx context.Context, m Message, queue string, delay RetryDelay) error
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
	return &Processor{cfg: cfg}
}

// Process handles one delivery and settles it. ctx is the task context: it is
// cancelled only to abandon the task (shutdown), which requeues it.
func (p *Processor) Process(ctx context.Context, d Delivery) Outcome {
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
	ctx = logging.WithLogger(ctx, log)
	log.Info("task received", logging.Event("task_received"))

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
		return p.publishRetry(ctx, d, e, entry.RetryPublished)
	case entry.Deliveries > p.cfg.MaxDeliveries:
		log.Error("poison message: too many deliveries without an outcome",
			logging.Event("poison_message"), slog.Int("deliveries", entry.Deliveries))
		te := domain.NewError(domain.CodeInternalError, fmt.Errorf("attempt delivered %d times without an outcome", entry.Deliveries))
		te.Retryable = false
		return p.finish(ctx, d, e, domain.NewFailed(e, te, p.cfg.Now()))
	}

	p.publishStarted(ctx, e)
	start := p.cfg.Now()
	assets, err := p.run(ctx, e, d.Body)
	log = log.With(slog.Int64(logging.KeyDurationMs, p.cfg.Now().Sub(start).Milliseconds()))
	ctx = logging.WithLogger(ctx, log)

	if err != nil && errors.Is(err, context.Canceled) && ctx.Err() != nil {
		log.Warn("task abandoned, requeued", logging.Err(err))
		p.settle(d, false, true)
		return OutcomeRequeued
	}
	if err == nil {
		return p.finish(ctx, d, e, domain.NewSucceeded(e, assets, p.cfg.Now()))
	}

	te := domain.AsTaskError(err)
	if te.Retryable && e.Attempt < domain.MaxAttempts {
		log.Warn("attempt failed, retry scheduled", logging.Event("retry_scheduled"),
			slog.String("code", string(te.Code)), logging.Err(te))
		if err := p.cfg.Log.RecordRetryScheduled(ctx, e.TaskID, e.Run, e.Attempt); err != nil {
			return p.recordFailed(ctx, d, e, err)
		}
		return p.publishRetry(ctx, d, e, false)
	}
	return p.finish(ctx, d, e, domain.NewFailed(e, te, p.cfg.Now()))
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
	if !p.publishWithRetry(ctx, "result", func(ctx context.Context) error { return p.cfg.Publisher.PublishResult(ctx, m) }) {
		p.settle(d, false, true)
		return OutcomeRequeued
	}
	log.Info("final result published again", slog.String("state", string(entry.State)))
	p.settle(d, entry.State == domain.StateSucceeded, false)
	return OutcomeReplayed
}

// publishRetry publishes the copy of the task for the next attempt (unless it
// is already confirmed), records it and acks the delivery.
func (p *Processor) publishRetry(ctx context.Context, d Delivery, e domain.Envelope, alreadyPublished bool) Outcome {
	log := logging.FromContext(ctx)
	if !alreadyPublished {
		m, err := retryCopy(d.Body, e)
		if err != nil {
			log.Error("cannot build retry copy", logging.Err(err))
			p.settle(d, false, true)
			return OutcomeRequeued
		}
		queue := taskQueues[e.TaskType]
		delay := retryDelay(e.Attempt)
		if !p.publishWithRetry(ctx, "retry", func(ctx context.Context) error {
			return p.cfg.Publisher.PublishRetry(ctx, m, queue, delay)
		}) {
			p.settle(d, false, true)
			return OutcomeRequeued
		}
		if err := p.cfg.Log.MarkRetryPublished(ctx, e.TaskID, e.Run, e.Attempt); err != nil {
			// The copy is out: at worst a redelivery publishes it again, and the
			// next attempt is then delivered twice (the task log replays it).
			log.Warn("cannot mark retry as published", logging.Err(err))
		}
	}
	p.settle(d, true, false)
	return OutcomeRetried
}

// retryCopy returns the task message for the next attempt: same body, with
// attempt + 1 and a new, deterministic messageId. Unknown fields are kept.
func retryCopy(body []byte, e domain.Envelope) (Message, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return Message{}, err
	}
	next := e.Attempt + 1
	id := domain.ResultMessageID(e.TaskID, e.Run, next, "campaign.task.retry")
	fields["attempt"] = json.RawMessage(fmt.Sprint(next))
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

// retryDelay is the wait before the next attempt: 10 s, 60 s, then 300 s (BR7).
func retryDelay(attempt int) RetryDelay {
	switch attempt {
	case 1:
		return RetryDelay10s
	case 2:
		return RetryDelay60s
	default:
		return RetryDelay300s
	}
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
		logging.FromContext(ctx).Warn("cannot publish task.started", logging.Event("publish_failed"), logging.Err(err))
		return
	}
	logging.FromContext(ctx).Info("task started", logging.Event("task_started"))
}

func (p *Processor) publishResult(ctx context.Context, e domain.Envelope, id string, body []byte) bool {
	m := Message{MessageID: id, CorrelationID: e.CorrelationID, Body: body}
	return p.publishWithRetry(ctx, "result", func(ctx context.Context) error { return p.cfg.Publisher.PublishResult(ctx, m) })
}

// publishWithRetry retries publish with backoff for at most PublishRetryBudget.
// It reports whether the broker confirmed the message.
func (p *Processor) publishWithRetry(ctx context.Context, kind string, publish func(context.Context) error) bool {
	ctx, cancel := context.WithTimeout(ctx, p.cfg.PublishRetryBudget)
	defer cancel()
	backoff := 100 * time.Millisecond
	for {
		err := publish(ctx)
		if err == nil {
			return true
		}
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
