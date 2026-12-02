package llm_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/config"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/llm"
)

// fakeClock is a manual clock for the control file reload.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock { return &fakeClock{t: time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func writeControl(t *testing.T, path string, ctl any) {
	t.Helper()
	raw, err := json.Marshal(ctl)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, 0o600))
}

// newSim returns a simulator without latency, failing with errType at rate.
func newSim(t *testing.T, rate float64, errType llm.SimErrorType) *llm.Simulator {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sim-control.json")
	writeControl(t, path, llm.SimControl{LatencyMs: [2]int{0, 0}, ErrorRate: rate, ErrorType: errType})
	return llm.NewSimulator(path, llm.WithSimSeed(1))
}

func sampleRequest(kind domain.AssetKind, format domain.FormatSpec) llm.Request {
	return llm.Request{
		Channel:   domain.ChannelLinkedIn,
		Kind:      kind,
		System:    "system prompt",
		User:      "user prompt",
		MaxTokens: llm.MaxTokens(kind),
		Format:    format,
	}
}

func TestSimulatorDefaultLatencyMatchesConfig(t *testing.T) {
	assert.Equal(t, config.SimulatorMaxLatency, llm.SimDefaultMaxLatency)
	ctl := llm.DefaultSimControl()
	assert.Equal(t, config.SimulatorMaxLatency.Milliseconds(), int64(ctl.LatencyMs[1]))
	assert.NoError(t, ctl.Validate())
}

func TestSimulatorDeterministic(t *testing.T) {
	sim := newSim(t, 0, llm.SimError5xx)
	req := sampleRequest(domain.KindPost, domain.FormatSpec{MaxChars: 3000, MinHashtags: 3, MaxHashtags: 5})

	first, err := sim.Generate(context.Background(), req)
	require.NoError(t, err)
	second, err := sim.Generate(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, first, second)
	assert.Equal(t, llm.SimModel, first.Model)
	assert.Positive(t, first.Usage.InputTokens)
	assert.Positive(t, first.Usage.OutputTokens)

	req.User = "another analysis"
	other, err := sim.Generate(context.Background(), req)
	require.NoError(t, err)
	assert.NotEqual(t, first.Output, other.Output)
}

func TestSimulatorContentFitsFormat(t *testing.T) {
	tests := map[domain.AssetKind]domain.FormatSpec{
		domain.KindPost:            {MaxChars: 3000, MinHashtags: 3, MaxHashtags: 5},
		domain.KindCaption:         {MaxChars: 2200, MaxHashtags: 30},
		domain.KindHashtags:        {MinHashtags: 5, MaxHashtags: 10},
		domain.KindMetaDescription: {MaxChars: 160},
		domain.KindArticle:         {MinWords: 600, MaxWords: 1200},
		domain.KindBlogArticle:     {MinWords: 800, MaxWords: 2000},
		domain.KindVideoScript:     {MaxWords: 200},
	}
	sim := newSim(t, 0, llm.SimError5xx)
	for kind, f := range tests {
		t.Run(string(kind), func(t *testing.T) {
			resp, err := sim.Generate(context.Background(), sampleRequest(kind, f))
			require.NoError(t, err)
			size := llm.Measure(resp.Output)
			if f.MaxChars > 0 {
				assert.LessOrEqual(t, size.Chars, f.MaxChars, "chars")
			}
			if f.MinWords > 0 {
				assert.GreaterOrEqual(t, size.Words, f.MinWords, "min words")
			}
			if f.MaxWords > 0 {
				assert.LessOrEqual(t, size.Words, f.MaxWords, "max words")
			}
			assert.GreaterOrEqual(t, size.Hashtags, f.MinHashtags, "min hashtags")
			if f.MaxHashtags > 0 {
				assert.LessOrEqual(t, size.Hashtags, f.MaxHashtags, "max hashtags")
			}
		})
	}
}

func TestSimulatorFailures(t *testing.T) {
	tests := map[llm.SimErrorType]struct {
		code  domain.Code
		cause error
	}{
		llm.SimError5xx:       {code: domain.CodeAIProviderUnavailable},
		llm.SimError429:       {code: domain.CodeAIProviderRateLimited},
		llm.SimErrorTimeout:   {code: domain.CodeAIProviderTimeout},
		llm.SimErrorRejected:  {code: domain.CodeAIProviderRejected},
		llm.SimErrorRefusal:   {code: domain.CodeAIContentRefused},
		llm.SimErrorLength:    {code: domain.CodeOutputConstraintViolation, cause: llm.ErrTruncated},
		llm.SimErrorMalformed: {code: domain.CodeOutputConstraintViolation, cause: llm.ErrMalformedOutput},
	}
	for errType, tt := range tests {
		t.Run(string(errType), func(t *testing.T) {
			sim := newSim(t, 1, errType)
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()

			_, err := sim.Generate(ctx, sampleRequest(domain.KindPost, domain.FormatSpec{}))
			te, ok := errors.AsType[*domain.TaskError](err)
			require.Truef(t, ok, "want *TaskError, got %T: %v", err, err)
			assert.Equal(t, tt.code, te.Code)
			if tt.cause != nil {
				assert.ErrorIs(t, err, tt.cause)
			}
		})
	}
}

func TestSimulatorOverlength(t *testing.T) {
	sim := newSim(t, 1, llm.SimErrorOverlength)
	f := domain.FormatSpec{MaxChars: 300, MaxHashtags: 3}
	resp, err := sim.Generate(context.Background(), sampleRequest(domain.KindPost, f))
	require.NoError(t, err)
	size := llm.Measure(resp.Output)
	assert.Greater(t, size.Chars, f.MaxChars)
	assert.Greater(t, size.Hashtags, f.MaxHashtags)
}

func TestSimulatorErrorRateZeroNeverFails(t *testing.T) {
	sim := newSim(t, 0, llm.SimError5xx)
	for range 50 {
		_, err := sim.Generate(context.Background(), sampleRequest(domain.KindCaption, domain.FormatSpec{}))
		require.NoError(t, err)
	}
}

func TestSimulatorCancellationIsNotATaskError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sim-control.json")
	writeControl(t, path, map[string]any{"latencyMs": []int{5000, 5000}})
	sim := llm.NewSimulator(path)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := sim.Generate(ctx, sampleRequest(domain.KindPost, domain.FormatSpec{}))
	require.ErrorIs(t, err, context.Canceled)
	_, isTaskErr := errors.AsType[*domain.TaskError](err)
	assert.False(t, isTaskErr)
}

func TestSimulatorLatency(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sim-control.json")
	writeControl(t, path, map[string]any{"latencyMs": []int{40, 40}})
	sim := llm.NewSimulator(path)

	start := time.Now()
	_, err := sim.Generate(context.Background(), sampleRequest(domain.KindPost, domain.FormatSpec{}))
	require.NoError(t, err)
	assert.GreaterOrEqual(t, time.Since(start), 40*time.Millisecond)

	// A latency longer than the deadline is a provider timeout.
	writeControl(t, path, map[string]any{"latencyMs": []int{5000, 5000}})
	sim = llm.NewSimulator(path)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err = sim.Generate(ctx, sampleRequest(domain.KindPost, domain.FormatSpec{}))
	te, ok := errors.AsType[*domain.TaskError](err)
	require.True(t, ok)
	assert.Equal(t, domain.CodeAIProviderTimeout, te.Code)
}

func TestSimulatorControlReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sim-control.json")
	clock := newFakeClock()
	sim := llm.NewSimulator(path, llm.WithSimClock(clock.Now))

	// No file: defaults.
	assert.Equal(t, llm.DefaultSimControl(), sim.Control())

	// A new file is seen only after the reload interval.
	writeControl(t, path, map[string]any{"errorRate": 1, "errorType": "429"})
	clock.Advance(500 * time.Millisecond)
	assert.Equal(t, llm.DefaultSimControl(), sim.Control())
	clock.Advance(time.Second)
	want := llm.DefaultSimControl()
	want.ErrorRate, want.ErrorType = 1, llm.SimError429
	assert.Equal(t, want, sim.Control(), "missing fields keep their default")

	// An invalid file keeps the last valid control.
	require.NoError(t, os.WriteFile(path, []byte(`{"errorRate": 7}`), 0o600))
	clock.Advance(time.Second)
	assert.Equal(t, want, sim.Control())

	// Back to a valid file.
	writeControl(t, path, map[string]any{"latencyMs": []int{0, 10}, "errorRate": 0.25, "errorType": "timeout"})
	clock.Advance(time.Second)
	assert.Equal(t, llm.SimControl{LatencyMs: [2]int{0, 10}, ErrorRate: 0.25, ErrorType: llm.SimErrorTimeout}, sim.Control())

	// Removing the file restores the defaults.
	require.NoError(t, os.Remove(path))
	clock.Advance(time.Second)
	assert.Equal(t, llm.DefaultSimControl(), sim.Control())
}

func TestSimControlValidate(t *testing.T) {
	tests := map[string]llm.SimControl{
		"negative latency":   {LatencyMs: [2]int{-1, 10}, ErrorType: llm.SimError5xx},
		"min above max":      {LatencyMs: [2]int{20, 10}, ErrorType: llm.SimError5xx},
		"latency too high":   {LatencyMs: [2]int{0, 3_600_000}, ErrorType: llm.SimError5xx},
		"rate above 1":       {ErrorRate: 1.5, ErrorType: llm.SimError5xx},
		"negative rate":      {ErrorRate: -0.1, ErrorType: llm.SimError5xx},
		"unknown error type": {ErrorType: "boom"},
	}
	for name, ctl := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Error(t, ctl.Validate())
		})
	}
}
