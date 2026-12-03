package domain

import (
	"errors"
	"time"
)

// TaskState is the state of a task run in the task log (docs/design.md §5.4).
type TaskState string

// Task log states.
const (
	// StateInProgress: an attempt was delivered and has no outcome yet.
	StateInProgress TaskState = "IN_PROGRESS"
	// StateRetryScheduled: the attempt failed with a retryable error; a copy
	// with the next attempt is (or must be) published to the retry exchange.
	StateRetryScheduled TaskState = "RETRY_SCHEDULED"
	// StateSucceeded and StateFailedFinal are final: the stored result is
	// published again on every later delivery.
	StateSucceeded   TaskState = "SUCCEEDED"
	StateFailedFinal TaskState = "FAILED_FINAL"
)

// Final reports whether the state ends the run.
func (s TaskState) Final() bool { return s == StateSucceeded || s == StateFailedFinal }

// LogEntry is the task log row of one run of a task, keyed by (TaskID, Run).
type LogEntry struct {
	TaskID   string
	Run      int
	TaskType TaskType
	// Attempt is the latest attempt delivered for this run.
	Attempt int
	State   TaskState
	// Deliveries counts the deliveries of Attempt (redeliveries included) that
	// did not end with a deferral: a deferral is an outcome (D12).
	Deliveries int
	// RetryPublished is set once the retry copy of Attempt is confirmed by the broker.
	RetryPublished bool
	// Result is the final result message, exactly as published. It holds IDs,
	// file references and error codes, never generated text.
	Result    []byte
	UpdatedAt time.Time
}

// ErrLogConflict means the entry changed under the caller: another delivery,
// possibly on another replica, recorded an outcome first.
var ErrLogConflict = errors.New("task log entry changed by another delivery")
