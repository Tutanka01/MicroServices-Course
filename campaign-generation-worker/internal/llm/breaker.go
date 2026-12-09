package llm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/sony/gobreaker/v2"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

// DefaultBreakerFailures is how many provider failures in a row open the
// circuit breaker (D12).
const DefaultBreakerFailures = 5

// BreakerState is the state of the circuit breaker. Its value is the one of
// the gw_circuit_breaker_state gauge.
type BreakerState int

// Breaker states.
const (
	BreakerClosed   BreakerState = 0 // calls go through
	BreakerOpen     BreakerState = 1 // calls are refused with CIRCUIT_OPEN
	BreakerHalfOpen BreakerState = 2 // one trial call goes through, the others are refused
)

func (s BreakerState) String() string {
	switch s {
	case BreakerOpen:
		return "open"
	case BreakerHalfOpen:
		return "half-open"
	default:
		return "closed"
	}
}

// BreakerConfig configures a Breaker.
type BreakerConfig struct {
	// OpenDuration is how long the breaker stays open before a trial call
	// (config.BreakerOpenDuration, scaled).
	OpenDuration time.Duration
	// Failures is how many provider failures in a row open the breaker;
	// 0 means DefaultBreakerFailures.
	Failures uint32
	// Logger reports the state changes. Nil means none.
	Logger *slog.Logger
	// OnStateChange is called on each state change (metrics). It runs under
	// the breaker's lock: it must be quick and must not call the breaker.
	OnStateChange func(from, to BreakerState)
}

// Breaker is a circuit breaker around a Provider (D12, sony/gobreaker): after
// Failures provider failures in a row it refuses calls for OpenDuration, then
// lets one trial call through (half-open); a success closes it, a failure
// opens it again.
//
// Only provider failures count: AI_PROVIDER_TIMEOUT, AI_PROVIDER_RATE_LIMITED
// and AI_PROVIDER_UNAVAILABLE. Answers that show the provider works (a
// rejected request, a refusal, an output that breaks the format) and
// cancellations are left out: they neither open nor close the breaker.
//
// A refused call returns CIRCUIT_OPEN (retryable): the task is deferred
// without using an attempt (task.decide). It is safe for concurrent use.
type Breaker struct {
	p  Provider
	cb *gobreaker.CircuitBreaker[Response]
}

var _ Provider = (*Breaker)(nil)

// NewBreaker returns p behind a circuit breaker.
func NewBreaker(p Provider, cfg BreakerConfig) *Breaker {
	failures := cfg.Failures
	if failures == 0 {
		failures = DefaultBreakerFailures
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Breaker{
		p: p,
		cb: gobreaker.NewCircuitBreaker[Response](gobreaker.Settings{
			Name:        "llm",
			MaxRequests: 1, // one trial call when half-open
			Interval:    0, // closed: counts are only reset by a success
			Timeout:     cfg.OpenDuration,
			ReadyToTrip: func(c gobreaker.Counts) bool { return c.ConsecutiveFailures >= failures },
			IsExcluded:  func(err error) bool { return err != nil && !countsAsFailure(err) },
			OnStateChange: func(_ string, from, to gobreaker.State) {
				f, t := breakerState(from), breakerState(to)
				level := slog.LevelInfo
				if t == BreakerOpen {
					level = slog.LevelWarn
				}
				logger.Log(context.Background(), level, "circuit breaker state changed",
					slog.String("event", "breaker_state_changed"), slog.String("provider", p.Name()),
					slog.String("from", f.String()), slog.String("to", t.String()))
				if cfg.OnStateChange != nil {
					cfg.OnStateChange(f, t)
				}
			},
		}),
	}
}

// Generate implements Provider: it calls the provider unless the breaker is
// open (or half-open with its trial call in progress).
func (b *Breaker) Generate(ctx context.Context, req Request) (Response, error) {
	resp, err := b.cb.Execute(func() (Response, error) { return b.p.Generate(ctx, req) })
	if errors.Is(err, gobreaker.ErrOpenState) || errors.Is(err, gobreaker.ErrTooManyRequests) {
		return Response{}, domain.NewError(domain.CodeCircuitOpen, fmt.Errorf("%s provider: %w", b.p.Name(), err))
	}
	return resp, err
}

// Name implements Provider: the name of the wrapped provider.
func (b *Breaker) Name() string { return b.p.Name() }

// State returns the current state. An open breaker whose open time is over
// is reported half-open.
func (b *Breaker) State() BreakerState { return breakerState(b.cb.State()) }

// countsAsFailure reports whether err is a provider failure (docs/design.md §6).
func countsAsFailure(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	te, ok := errors.AsType[*domain.TaskError](err)
	if !ok {
		return false
	}
	switch te.Code {
	case domain.CodeAIProviderTimeout, domain.CodeAIProviderRateLimited, domain.CodeAIProviderUnavailable:
		return true
	}
	return false
}

func breakerState(s gobreaker.State) BreakerState {
	switch s {
	case gobreaker.StateOpen:
		return BreakerOpen
	case gobreaker.StateHalfOpen:
		return BreakerHalfOpen
	default:
		return BreakerClosed
	}
}
