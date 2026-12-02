package llm_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/llm"
)

// step is one scripted provider answer.
type step struct {
	out llm.Output
	err error
}

// scriptedProvider answers with its steps in order and records the requests.
type scriptedProvider struct {
	steps []step
	reqs  []llm.Request
}

func (p *scriptedProvider) Name() string { return "scripted" }

func (p *scriptedProvider) Generate(ctx context.Context, req llm.Request) (llm.Response, error) {
	p.reqs = append(p.reqs, req)
	if len(p.steps) == 0 {
		return llm.Response{}, errors.New("unexpected call")
	}
	s := p.steps[0]
	p.steps = p.steps[1:]
	if s.err != nil {
		return llm.Response{}, s.err
	}
	if _, ok := ctx.Deadline(); !ok {
		return llm.Response{}, errors.New("call without deadline")
	}
	return llm.Response{Output: s.out, Model: "m", Usage: llm.Usage{InputTokens: 10, OutputTokens: 5}}, nil
}

func postRequest() llm.Request {
	return llm.Request{
		Kind:      domain.KindPost,
		System:    "SYSTEM",
		User:      "USER",
		MaxTokens: 600,
		Format:    domain.FormatSpec{MaxChars: 200, MinHashtags: 2, MaxHashtags: 3},
	}
}

var (
	goodPost = llm.Output{Body: "A short post.", Hashtags: []string{"a", "b"}}
	longPost = llm.Output{Body: strings.Repeat("word ", 60), Hashtags: []string{"a", "b"}}
)

func outputErr(cause error) error {
	return domain.NewError(domain.CodeOutputConstraintViolation, cause)
}

func requireTaskCode(t *testing.T, err error, want domain.Code) {
	t.Helper()
	te, ok := errors.AsType[*domain.TaskError](err)
	require.Truef(t, ok, "want *TaskError, got %T: %v", err, err)
	assert.Equal(t, want, te.Code)
}

func TestGenerateValidFirstTime(t *testing.T) {
	p := &scriptedProvider{steps: []step{{out: llm.Output{Body: " A short post. ", Hashtags: []string{"#a", "b", "c", "d"}}}}}
	gen, err := llm.Generator{Provider: p, CallTimeout: time.Second}.Generate(context.Background(), postRequest())
	require.NoError(t, err)
	assert.Equal(t, 1, gen.Calls)
	assert.Equal(t, llm.Output{Body: "A short post.", Hashtags: []string{"a", "b", "c"}}, gen.Output, "normalized, extra hashtag dropped")
	assert.Empty(t, gen.Violations)
	assert.Equal(t, llm.Usage{InputTokens: 10, OutputTokens: 5}, gen.Usage)
}

func TestGenerateRepairsViolations(t *testing.T) {
	p := &scriptedProvider{steps: []step{{out: longPost}, {out: goodPost}}}
	gen, err := llm.Generator{Provider: p, CallTimeout: time.Second}.Generate(context.Background(), postRequest())
	require.NoError(t, err)
	assert.Equal(t, 2, gen.Calls)
	assert.Equal(t, goodPost, gen.Output)
	require.Len(t, gen.Violations, 1)
	assert.Equal(t, llm.Usage{InputTokens: 20, OutputTokens: 10}, gen.Usage)

	repair := p.reqs[1]
	assert.True(t, strings.HasPrefix(repair.System, "SYSTEM"))
	assert.Contains(t, repair.System, "Correction:")
	assert.Contains(t, repair.System, "at most 200 allowed")
	assert.Contains(t, repair.User, "<previous_answer>")
	assert.Equal(t, 600, repair.MaxTokens)
}

func TestGenerateRepairFails(t *testing.T) {
	p := &scriptedProvider{steps: []step{{out: longPost}, {out: longPost}}}
	gen, err := llm.Generator{Provider: p, CallTimeout: time.Second}.Generate(context.Background(), postRequest())
	requireTaskCode(t, err, domain.CodeOutputConstraintViolation)
	assert.Equal(t, llm.MaxCallsPerAttempt, gen.Calls)
	assert.NotContains(t, err.Error(), "word word", "error details never quote the output")
}

func TestGenerateTruncatedRetriesWithLargerBudget(t *testing.T) {
	p := &scriptedProvider{steps: []step{{err: outputErr(llm.ErrTruncated)}, {out: goodPost}}}
	gen, err := llm.Generator{Provider: p, CallTimeout: time.Second}.Generate(context.Background(), postRequest())
	require.NoError(t, err)
	assert.Equal(t, 2, gen.Calls)
	assert.Equal(t, 1200, p.reqs[1].MaxTokens)
	assert.NotContains(t, p.reqs[1].User, "<previous_answer>")
}

func TestGenerateMalformedThenMalformed(t *testing.T) {
	p := &scriptedProvider{steps: []step{{err: outputErr(llm.ErrMalformedOutput)}, {err: outputErr(llm.ErrMalformedOutput)}}}
	_, err := llm.Generator{Provider: p, CallTimeout: time.Second}.Generate(context.Background(), postRequest())
	requireTaskCode(t, err, domain.CodeOutputConstraintViolation)
	assert.ErrorIs(t, err, llm.ErrMalformedOutput)
}

func TestGenerateProviderErrorsAreNotRepaired(t *testing.T) {
	for _, code := range []domain.Code{
		domain.CodeAIProviderTimeout, domain.CodeAIProviderUnavailable,
		domain.CodeAIProviderRateLimited, domain.CodeAIProviderRejected, domain.CodeAIContentRefused,
	} {
		t.Run(string(code), func(t *testing.T) {
			p := &scriptedProvider{steps: []step{{err: domain.NewError(code, errors.New("x"))}}}
			gen, err := llm.Generator{Provider: p, CallTimeout: time.Second}.Generate(context.Background(), postRequest())
			requireTaskCode(t, err, code)
			assert.Equal(t, 1, gen.Calls)
		})
	}

	t.Run("error during the repair call", func(t *testing.T) {
		p := &scriptedProvider{steps: []step{{out: longPost}, {err: domain.NewError(domain.CodeAIProviderUnavailable, nil)}}}
		_, err := llm.Generator{Provider: p, CallTimeout: time.Second}.Generate(context.Background(), postRequest())
		requireTaskCode(t, err, domain.CodeAIProviderUnavailable)
	})
}

func TestGenerateWithSimulator(t *testing.T) {
	in := samplePromptInput()
	for _, kind := range []domain.AssetKind{domain.KindPost, domain.KindArticle} {
		in.Kind = kind
		req, err := llm.BuildRequest(in)
		require.NoError(t, err)
		gen, err := llm.Generator{Provider: newSim(t, 0, llm.SimError5xx), CallTimeout: time.Second}.
			Generate(context.Background(), req)
		require.NoError(t, err, kind)
		assert.Equal(t, 1, gen.Calls, kind)
		assert.NotEmpty(t, llm.Render(kind, gen.Output))
	}

	t.Run("call timeout", func(t *testing.T) {
		req, err := llm.BuildRequest(samplePromptInput())
		require.NoError(t, err)
		_, err = llm.Generator{Provider: newSim(t, 1, llm.SimErrorTimeout), CallTimeout: 20 * time.Millisecond}.
			Generate(context.Background(), req)
		requireTaskCode(t, err, domain.CodeAIProviderTimeout)
	})
}
