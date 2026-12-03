package llm_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/llm"
)

// switchProvider fails with err while it is set, else succeeds. It counts its
// calls and can hold a call until released.
type switchProvider struct {
	mu    sync.Mutex
	err   error
	calls int
	hold  chan struct{} // when set, a call waits for it to be closed
}

func (p *switchProvider) Name() string { return "switch" }

func (p *switchProvider) set(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.err = err
}

func (p *switchProvider) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func (p *switchProvider) Generate(context.Context, llm.Request) (llm.Response, error) {
	p.mu.Lock()
	p.calls++
	err, hold := p.err, p.hold
	p.mu.Unlock()
	if hold != nil {
		<-hold
	}
	if err != nil {
		return llm.Response{}, err
	}
	return llm.Response{Output: goodPost, Model: "m"}, nil
}

// transitions records the state changes reported by the breaker.
type transitions struct {
	mu   sync.Mutex
	list []string
}

func (tr *transitions) add(from, to llm.BreakerState) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.list = append(tr.list, from.String()+">"+to.String())
}

func (tr *transitions) get() []string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return append([]string(nil), tr.list...)
}

const openWindow = 50 * time.Millisecond

func newTestBreaker(p llm.Provider, logs *bytes.Buffer) (*llm.Breaker, *transitions) {
	tr := &transitions{}
	b := llm.NewBreaker(p, llm.BreakerConfig{
		OpenDuration:  openWindow,
		Logger:        slog.New(slog.NewJSONHandler(logs, nil)),
		OnStateChange: tr.add,
	})
	return b, tr
}

var unavailable = domain.NewError(domain.CodeAIProviderUnavailable, errors.New("503"))

func call(b *llm.Breaker) error {
	_, err := b.Generate(context.Background(), postRequest())
	return err
}

// D12: 5 provider failures in a row open the breaker; after the open window
// one trial call goes through; its success closes the breaker.
func TestBreakerClosedOpenHalfOpenClosed(t *testing.T) {
	p := &switchProvider{err: unavailable}
	var logs bytes.Buffer
	b, tr := newTestBreaker(p, &logs)

	for i := range llm.DefaultBreakerFailures {
		requireTaskCode(t, call(b), domain.CodeAIProviderUnavailable)
		if i < llm.DefaultBreakerFailures-1 {
			assert.Equal(t, llm.BreakerClosed, b.State())
		}
	}
	assert.Equal(t, llm.BreakerOpen, b.State())

	// Open: refused without calling the provider.
	err := call(b)
	requireTaskCode(t, err, domain.CodeCircuitOpen)
	te, _ := errors.AsType[*domain.TaskError](err)
	assert.True(t, te.Retryable)
	assert.Equal(t, llm.DefaultBreakerFailures, p.count())

	require.Eventually(t, func() bool { return b.State() == llm.BreakerHalfOpen }, time.Second, 5*time.Millisecond)
	p.set(nil)
	require.NoError(t, call(b), "the trial call goes through")
	assert.Equal(t, llm.BreakerClosed, b.State())
	assert.Equal(t, []string{"closed>open", "open>half-open", "half-open>closed"}, tr.get())
	assert.Contains(t, logs.String(), `"event":"breaker_state_changed"`)
}

func TestBreakerTrialFailureOpensAgain(t *testing.T) {
	p := &switchProvider{err: unavailable}
	var logs bytes.Buffer
	b, tr := newTestBreaker(p, &logs)
	for range llm.DefaultBreakerFailures {
		_ = call(b)
	}
	require.Eventually(t, func() bool { return b.State() == llm.BreakerHalfOpen }, time.Second, 5*time.Millisecond)
	requireTaskCode(t, call(b), domain.CodeAIProviderUnavailable)
	assert.Equal(t, llm.BreakerOpen, b.State())
	assert.Equal(t, []string{"closed>open", "open>half-open", "half-open>open"}, tr.get())
}

// While the trial call runs, the other calls are refused with CIRCUIT_OPEN.
func TestBreakerHalfOpenLetsOneCallThrough(t *testing.T) {
	p := &switchProvider{err: unavailable}
	var logs bytes.Buffer
	b, _ := newTestBreaker(p, &logs)
	for range llm.DefaultBreakerFailures {
		_ = call(b)
	}
	require.Eventually(t, func() bool { return b.State() == llm.BreakerHalfOpen }, time.Second, 5*time.Millisecond)

	hold := make(chan struct{})
	p.mu.Lock()
	p.err, p.hold = nil, hold
	p.mu.Unlock()
	trial := make(chan error, 1)
	go func() { trial <- call(b) }()
	require.Eventually(t, func() bool { return p.count() == llm.DefaultBreakerFailures+1 }, time.Second, time.Millisecond)

	requireTaskCode(t, call(b), domain.CodeCircuitOpen)
	close(hold)
	require.NoError(t, <-trial)
	assert.Equal(t, llm.BreakerClosed, b.State())
}

// Only provider failures count: answers showing that the provider works, and
// cancellations, never open the breaker.
func TestBreakerCountsOnlyProviderFailures(t *testing.T) {
	excluded := []error{
		domain.NewError(domain.CodeAIProviderRejected, errors.New("401")),
		domain.NewError(domain.CodeAIContentRefused, errors.New("refusal")),
		domain.NewError(domain.CodeOutputConstraintViolation, llm.ErrMalformedOutput),
		fmt.Errorf("call: %w", context.Canceled),
	}
	for _, err := range excluded {
		t.Run(err.Error(), func(t *testing.T) {
			p := &switchProvider{err: err}
			var logs bytes.Buffer
			b, _ := newTestBreaker(p, &logs)
			for range 2 * llm.DefaultBreakerFailures {
				assert.ErrorIs(t, call(b), err)
			}
			assert.Equal(t, llm.BreakerClosed, b.State())
		})
	}

	for _, code := range []domain.Code{domain.CodeAIProviderTimeout, domain.CodeAIProviderRateLimited, domain.CodeAIProviderUnavailable} {
		t.Run(string(code), func(t *testing.T) {
			p := &switchProvider{err: domain.NewError(code, errors.New("x"))}
			var logs bytes.Buffer
			b, _ := newTestBreaker(p, &logs)
			for range llm.DefaultBreakerFailures {
				_ = call(b)
			}
			assert.Equal(t, llm.BreakerOpen, b.State())
		})
	}
}

// A success in between resets the count: failures must be consecutive.
func TestBreakerNeedsConsecutiveFailures(t *testing.T) {
	p := &switchProvider{}
	var logs bytes.Buffer
	b, _ := newTestBreaker(p, &logs)
	for range 3 {
		p.set(unavailable)
		for range llm.DefaultBreakerFailures - 1 {
			_ = call(b)
		}
		p.set(nil)
		require.NoError(t, call(b))
	}
	assert.Equal(t, llm.BreakerClosed, b.State())
	assert.Equal(t, "switch", b.Name())
}
