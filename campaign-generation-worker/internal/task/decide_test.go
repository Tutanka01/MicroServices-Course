package task

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

// specRetryable is the "Retryable" column of the error code table
// (implementation plan §5.5), written out here so that the test does not
// depend on the code under test.
var specRetryable = map[domain.Code]bool{
	domain.CodeInvalidMessage:            false,
	domain.CodeUnsupportedAssetKind:      false,
	domain.CodeInputNotFound:             false,
	domain.CodeInputTooLarge:             false,
	domain.CodeTenantMismatch:            false,
	domain.CodeGuidelineVersionMismatch:  false,
	domain.CodeAIProviderRejected:        false,
	domain.CodeAIContentRefused:          false,
	domain.CodeOutputConstraintViolation: false,
	domain.CodeAIProviderTimeout:         true,
	domain.CodeAIProviderRateLimited:     true,
	domain.CodeAIProviderUnavailable:     true,
	domain.CodeCircuitOpen:               true,
	domain.CodeDependencyUnavailable:     true,
	domain.CodeInternalError:             true,
}

// tierOfAttempt is the wait after each failed attempt (BR7).
var tierOfAttempt = map[int]RetryDelay{1: RetryDelay10s, 2: RetryDelay60s, 3: RetryDelay300s}

// TestDecideMatrix covers every code × attempts 1–4 × deferrals 0–3 against the
// outcome table of the processing protocol (§4.1) and D12.
func TestDecideMatrix(t *testing.T) {
	for code, retryable := range specRetryable {
		require.Equal(t, retryable, code.Retryable(), "domain default of %s", code)
		for attempt := 1; attempt <= domain.MaxAttempts; attempt++ {
			for deferrals := 0; deferrals <= MaxDeferrals; deferrals++ {
				name := fmt.Sprintf("%s/attempt=%d/deferrals=%d", code, attempt, deferrals)
				t.Run(name, func(t *testing.T) {
					got := decide(domain.NewError(code, errors.New("detail")), attempt, deferrals)
					require.NotNil(t, got.err)
					assert.Equal(t, code, got.err.Code)

					switch {
					case !retryable:
						assert.Equal(t, actionFail, got.kind)
						assert.False(t, got.exhausted, "a permanent error does not exhaust retries")
					case code == domain.CodeCircuitOpen && deferrals < MaxDeferrals:
						assert.Equal(t, actionDefer, got.kind)
						assert.Equal(t, RetryDelay60s, got.delay)
					case attempt < domain.MaxAttempts:
						assert.Equal(t, actionRetry, got.kind)
						assert.Equal(t, tierOfAttempt[attempt], got.delay)
					default:
						assert.Equal(t, actionFail, got.kind)
						assert.True(t, got.exhausted)
					}
				})
			}
		}
	}
}

// The rows of the outcome table, written out one by one.
func TestDecideRows(t *testing.T) {
	cases := []struct {
		name      string
		err       error
		attempt   int
		deferrals int
		want      action
	}{
		{"retryable, first attempt", domain.NewError(domain.CodeAIProviderUnavailable, nil), 1, 0,
			action{kind: actionRetry, delay: RetryDelay10s}},
		{"retryable, third attempt", domain.NewError(domain.CodeAIProviderTimeout, nil), 3, 0,
			action{kind: actionRetry, delay: RetryDelay300s}},
		{"retryable, last attempt", domain.NewError(domain.CodeDependencyUnavailable, nil), 4, 0,
			action{kind: actionFail, exhausted: true}},
		{"permanent, first attempt", domain.NewError(domain.CodeTenantMismatch, nil), 1, 0,
			action{kind: actionFail}},
		{"permanent, last attempt", domain.NewError(domain.CodeOutputConstraintViolation, nil), 4, 0,
			action{kind: actionFail}},
		{"breaker open: same attempt, 60 s", domain.NewError(domain.CodeCircuitOpen, nil), 1, 0,
			action{kind: actionDefer, delay: RetryDelay60s}},
		{"breaker open on the last attempt: still deferred", domain.NewError(domain.CodeCircuitOpen, nil), 4, 2,
			action{kind: actionDefer, delay: RetryDelay60s}},
		{"breaker open, budget used: normal retry", domain.NewError(domain.CodeCircuitOpen, nil), 2, 3,
			action{kind: actionRetry, delay: RetryDelay60s}},
		{"breaker open, budget used, last attempt", domain.NewError(domain.CodeCircuitOpen, nil), 4, 3,
			action{kind: actionFail, exhausted: true}},
		{"breaker open, deferrals above the budget", domain.NewError(domain.CodeCircuitOpen, nil), 1, 7,
			action{kind: actionRetry, delay: RetryDelay10s}},
		{"plain error is INTERNAL_ERROR, retried", errors.New("boom"), 1, 0,
			action{kind: actionRetry, delay: RetryDelay10s}},
		{"wrapped task error is found", fmt.Errorf("fetch: %w", domain.NewError(domain.CodeInputNotFound, nil)), 1, 0,
			action{kind: actionFail}},
		{"retryable code made permanent (poison)", &domain.TaskError{Code: domain.CodeInternalError}, 1, 0,
			action{kind: actionFail}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := decide(c.err, c.attempt, c.deferrals)
			assert.Equal(t, c.want.kind, got.kind, "kind %s", got.kind)
			assert.Equal(t, c.want.delay, got.delay)
			assert.Equal(t, c.want.exhausted, got.exhausted)
		})
	}
}

// AI_PROVIDER_RATE_LIMITED waits at least the Retry-After hint.
func TestDecideRetryAfter(t *testing.T) {
	cases := []struct {
		attempt    int
		retryAfter time.Duration
		want       RetryDelay
	}{
		{1, 0, RetryDelay10s},
		{1, 5 * time.Second, RetryDelay10s},
		{1, 10 * time.Second, RetryDelay10s},
		{1, 11 * time.Second, RetryDelay60s},
		{1, 60 * time.Second, RetryDelay60s},
		{1, 61 * time.Second, RetryDelay300s},
		{1, time.Hour, RetryDelay300s}, // the longest tier is the most we can wait
		{2, 5 * time.Second, RetryDelay60s},
		{2, 2 * time.Minute, RetryDelay300s},
		{3, 5 * time.Second, RetryDelay300s},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("attempt=%d/retryAfter=%s", c.attempt, c.retryAfter), func(t *testing.T) {
			te := domain.NewError(domain.CodeAIProviderRateLimited, nil)
			te.RetryAfter = c.retryAfter
			got := decide(te, c.attempt, 0)
			assert.Equal(t, actionRetry, got.kind)
			assert.Equal(t, c.want, got.delay)
		})
	}

	te := domain.NewError(domain.CodeAIProviderRateLimited, nil)
	te.RetryAfter = time.Minute
	assert.Equal(t, action{kind: actionFail, err: te, exhausted: true}, decide(te, domain.MaxAttempts, 0),
		"a hint does not add an attempt")
}

func TestParseDeferrals(t *testing.T) {
	cases := []struct {
		in   any
		want int
	}{
		{nil, 0},
		{"0", 0},
		{"2", 2},
		{"3", 3},
		{"99", MaxDeferrals},
		{"-1", 0},
		{"two", 0},
		{int32(1), 1},
		{int64(2), 2},
		{1, 1},
		{1.5, 0},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, ParseDeferrals(c.in), "%#v", c.in)
	}
}
