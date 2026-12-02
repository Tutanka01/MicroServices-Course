package task

import (
	"time"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

// MaxDeferrals is how many times a task may be put off because the circuit
// breaker is open, without using an attempt (D12). The budget is per task run:
// after it, CIRCUIT_OPEN counts as a normal retryable failure.
const MaxDeferrals = 3

// deferDelay is the wait of a deferred task (D12).
const deferDelay = RetryDelay60s

// retryTiers are the retry delays, shortest first, with their nominal
// (real-world) length. The retry queues apply them, scaled by TIME_SCALE.
var retryTiers = []struct {
	delay RetryDelay
	d     time.Duration
}{
	{RetryDelay10s, 10 * time.Second},
	{RetryDelay60s, 60 * time.Second},
	{RetryDelay300s, 300 * time.Second},
}

// actionKind says what to do with a failed attempt.
type actionKind int

const (
	// actionFail ends the run: task.failed, then dead-letter.
	actionFail actionKind = iota
	// actionRetry publishes a copy with the next attempt.
	actionRetry
	// actionDefer publishes a copy with the same attempt (breaker open).
	actionDefer
)

func (k actionKind) String() string {
	switch k {
	case actionRetry:
		return "retry"
	case actionDefer:
		return "defer"
	default:
		return "fail"
	}
}

// action is the decision for a failed attempt.
type action struct {
	kind actionKind
	// delay selects the retry queue (retry and defer only).
	delay RetryDelay
	// err is the error of the attempt.
	err *domain.TaskError
	// exhausted is set when a retryable error ends the run because the last
	// attempt failed (retriesExhausted in task.failed).
	exhausted bool
}

// decide chooses what follows a failed attempt (docs/design.md §5.1, BR7, D12):
//
//   - non-retryable error → fail;
//   - CIRCUIT_OPEN with deferrals left → defer: same attempt, 60 s;
//   - retryable error before the last attempt → retry, waiting 10 s, 60 s, then
//     300 s, or longer when the error carries a Retry-After hint;
//   - retryable error on the last attempt → fail, retries exhausted.
//
// err must not be nil; an error that is not a *domain.TaskError counts as
// INTERNAL_ERROR (retryable). attempt is the failed attempt (1 to
// domain.MaxAttempts), deferrals the deferrals already used by the run.
func decide(err error, attempt, deferrals int) action {
	te := domain.AsTaskError(err)
	switch {
	case !te.Retryable:
		return action{kind: actionFail, err: te}
	case te.Code == domain.CodeCircuitOpen && deferrals < MaxDeferrals:
		return action{kind: actionDefer, delay: deferDelay, err: te}
	case attempt < domain.MaxAttempts:
		return action{kind: actionRetry, delay: retryDelay(attempt, te.RetryAfter), err: te}
	default:
		return action{kind: actionFail, err: te, exhausted: true}
	}
}

// retryDelay is the wait after the failed attempt: the tier of the attempt
// (10 s, 60 s, then 300 s), or the shortest longer tier that covers
// retryAfter. A hint above the longest tier gets the longest tier.
func retryDelay(attempt int, retryAfter time.Duration) RetryDelay {
	i := min(max(attempt, 1), len(retryTiers)) - 1
	for i < len(retryTiers)-1 && retryTiers[i].d < retryAfter {
		i++
	}
	return retryTiers[i].delay
}
