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
}

// nopObserver is the Observer of a Config without one.
type nopObserver struct{}

func (nopObserver) HandlerStarted(domain.TaskType)                    {}
func (nopObserver) HandlerFinished(domain.TaskType, time.Duration)    {}
func (nopObserver) DeliveryDone(domain.TaskType, string, domain.Code) {}
