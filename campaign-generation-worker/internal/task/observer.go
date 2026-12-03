package task

import (
	"time"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

// Observer is told what happens to deliveries (metrics). Calls must be cheap and never block.
type Observer interface {
	// HandlerStarted is called right before a handler runs.
	HandlerStarted(taskType domain.TaskType)
	// HandlerFinished is called exactly once after each HandlerStarted, with the handler's duration.
	HandlerFinished(taskType domain.TaskType, d time.Duration)
	// DeliveryDone is called exactly once per Process call with its Outcome (as a string) and the
	// error code of the attempt ("" when there is none). taskType is "" when the message could not be decoded.
	//
	// taskType is also "" when the message names a task type this worker does not
	// consume, so that a bad message cannot create new label values.
	DeliveryDone(taskType domain.TaskType, outcome string, code domain.Code)
	// TaskEnded is called once per run, when its final outcome (success or
	// failure) is recorded, with the attempt that ended it. Replays are not reported.
	TaskEnded(taskType domain.TaskType, attempt int)
	// PublishFailed is called for each publish the broker did not confirm.
	// kind is PublishStarted, PublishResult or PublishRetry.
	PublishFailed(kind string)
	// TaskWaited is called with the time a task spent in its queue before
	// this worker took it: first attempt, first delivery, not deferred, and
	// only when the publisher set the AMQP timestamp (Delivery.PublishedAt).
	TaskWaited(taskType domain.TaskType, d time.Duration)
}

// Kinds of publish, for Observer.PublishFailed and the logs.
const (
	PublishStarted = "started" // task.started, best effort
	PublishResult  = "result"  // task.succeeded or task.failed
	PublishRetry   = "retry"   // task copy for a retry or a deferral
)

// nopObserver is the Observer of a Config without one.
type nopObserver struct{}

func (nopObserver) HandlerStarted(domain.TaskType)                    {}
func (nopObserver) HandlerFinished(domain.TaskType, time.Duration)    {}
func (nopObserver) DeliveryDone(domain.TaskType, string, domain.Code) {}
func (nopObserver) TaskEnded(domain.TaskType, int)                    {}
func (nopObserver) PublishFailed(string)                              {}
func (nopObserver) TaskWaited(domain.TaskType, time.Duration)         {}
