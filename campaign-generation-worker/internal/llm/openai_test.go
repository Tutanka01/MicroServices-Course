package llm_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/llm"
)

// fakeKey looks like an OpenAI key; the tests prove it never leaks.
const fakeKey = "sk-proj-FAKEfakeFAKEfake0123456789" // gitleaks:allow (fake key)

// fakeOpenAI is an httptest server answering POST /v1/chat/completions with
// the handler of the test; it records each request.
type fakeOpenAI struct {
	srv *httptest.Server

	mu       sync.Mutex
	requests []recordedRequest
	answer   func(w http.ResponseWriter, r *http.Request)
}

type recordedRequest struct {
	method, path, auth string
	body               map[string]any
}

func newFakeOpenAI(t *testing.T, answer func(w http.ResponseWriter, r *http.Request)) *fakeOpenAI {
	t.Helper()
	f := &fakeOpenAI{answer: answer}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		f.mu.Lock()
		f.requests = append(f.requests, recordedRequest{r.Method, r.URL.Path, r.Header.Get("Authorization"), body})
		f.mu.Unlock()
		f.answer(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeOpenAI) calls() []recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedRequest(nil), f.requests...)
}

func (f *fakeOpenAI) provider(t *testing.T, cfg llm.OpenAIConfig) *llm.OpenAI {
	t.Helper()
	cfg.APIKey, cfg.BaseURL = fakeKey, f.srv.URL+"/v1/"
	if cfg.Model == "" {
		cfg.Model = "gpt-test"
	}
	p, err := llm.NewOpenAI(cfg)
	require.NoError(t, err)
	return p
}

var openAIOutput = llm.Output{
	Body:         "Is your plant paying too much for energy? Meet the X200.",
	Hashtags:     []string{"pumps", "energy"},
	CallToAction: "Book a demo",
	Sections:     []llm.Section{},
	Scenes:       []llm.Scene{},
}

// completion writes a chat completion with one choice.
func completion(w http.ResponseWriter, message map[string]any, finishReason string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id": "chatcmpl-1", "object": "chat.completion", "created": 1764750000, "model": "gpt-test-2026-01-01",
		"choices": []any{map[string]any{"index": 0, "message": message, "finish_reason": finishReason, "logprobs": nil}},
		"usage":   map[string]any{"prompt_tokens": 1200, "completion_tokens": 300, "total_tokens": 1500},
	})
}

func contentMessage(t *testing.T, out any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(out)
	require.NoError(t, err)
	return map[string]any{"role": "assistant", "content": string(raw), "refusal": nil}
}

// apiError writes an OpenAI error answer.
func apiError(w http.ResponseWriter, status int, code, message string, header map[string]string) {
	for k, v := range header {
		w.Header().Set(k, v)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{"message": message, "type": "invalid_request_error", "param": nil, "code": code},
	})
}

func openAIRequest() llm.Request {
	return llm.Request{
		Channel: domain.ChannelLinkedIn, Kind: domain.KindPost,
		System: "You write LinkedIn posts.", User: "<task>LINKEDIN POST</task>", MaxTokens: 600,
	}
}

func requireCode(t *testing.T, err error, code domain.Code) *domain.TaskError {
	t.Helper()
	te, ok := errors.AsType[*domain.TaskError](err)
	require.True(t, ok, "want a *domain.TaskError, got %v", err)
	require.Equal(t, code, te.Code, "%v", err)
	return te
}

func TestOpenAISuccess(t *testing.T) {
	f := newFakeOpenAI(t, func(w http.ResponseWriter, r *http.Request) {
		completion(w, contentMessage(t, openAIOutput), "stop")
	})
	resp, err := f.provider(t, llm.OpenAIConfig{}).Generate(context.Background(), openAIRequest())
	require.NoError(t, err)
	assert.Equal(t, openAIOutput, resp.Output)
	assert.Equal(t, "gpt-test-2026-01-01", resp.Model, "the model that answered")
	assert.Equal(t, llm.Usage{InputTokens: 1200, OutputTokens: 300}, resp.Usage)

	calls := f.calls()
	require.Len(t, calls, 1)
	c := calls[0]
	assert.Equal(t, "POST", c.method)
	assert.Equal(t, "/v1/chat/completions", c.path)
	assert.Equal(t, "Bearer "+fakeKey, c.auth)
	b := c.body
	assert.Equal(t, "gpt-test", b["model"])
	assert.Equal(t, false, b["store"], "never stored by OpenAI")
	assert.InDelta(t, 1, b["n"], 0)
	assert.InDelta(t, 600, b["max_completion_tokens"], 0)
	assert.NotContains(t, b, "temperature", "unset: the model default")
	assert.NotContains(t, b, "tools", "no tool given to the model")
	assert.Equal(t, []any{
		map[string]any{"role": "system", "content": "You write LinkedIn posts."},
		map[string]any{"role": "user", "content": "<task>LINKEDIN POST</task>"},
	}, b["messages"])

	format := b["response_format"].(map[string]any)
	assert.Equal(t, "json_schema", format["type"])
	js := format["json_schema"].(map[string]any)
	assert.Equal(t, true, js["strict"])
	schema := js["schema"].(map[string]any)
	assert.Equal(t, false, schema["additionalProperties"])
	assert.ElementsMatch(t, []any{"title", "body", "hashtags", "callToAction", "sections", "scenes"}, schema["required"])
	for _, list := range []string{"sections", "scenes"} {
		items := schema["properties"].(map[string]any)[list].(map[string]any)["items"].(map[string]any)
		assert.Equal(t, false, items["additionalProperties"], list)
		assert.Len(t, items["required"], len(items["properties"].(map[string]any)), "strict: every property required")
	}
}

func TestOpenAITemperature(t *testing.T) {
	f := newFakeOpenAI(t, func(w http.ResponseWriter, r *http.Request) {
		completion(w, contentMessage(t, openAIOutput), "stop")
	})
	temp := 0.3
	_, err := f.provider(t, llm.OpenAIConfig{Temperature: &temp}).Generate(context.Background(), openAIRequest())
	require.NoError(t, err)
	assert.InDelta(t, 0.3, f.calls()[0].body["temperature"], 1e-9)
}

func TestOpenAIAnswers(t *testing.T) {
	tests := []struct {
		name      string
		answer    func(t *testing.T) func(w http.ResponseWriter, r *http.Request)
		code      domain.Code
		retryable bool
		wrapped   error // the cause a repair call looks for
	}{
		{"refusal", func(*testing.T) func(w http.ResponseWriter, r *http.Request) {
			return func(w http.ResponseWriter, _ *http.Request) {
				completion(w, map[string]any{"role": "assistant", "content": nil, "refusal": "I can't help with that."}, "stop")
			}
		}, domain.CodeAIContentRefused, false, nil},
		{"content filter", func(*testing.T) func(w http.ResponseWriter, r *http.Request) {
			return func(w http.ResponseWriter, _ *http.Request) {
				completion(w, map[string]any{"role": "assistant", "content": ""}, "content_filter")
			}
		}, domain.CodeAIContentRefused, false, nil},
		{"length", func(*testing.T) func(w http.ResponseWriter, r *http.Request) {
			return func(w http.ResponseWriter, _ *http.Request) {
				completion(w, map[string]any{"role": "assistant", "content": `{"title":"","body":"Is your pla`}, "length")
			}
		}, domain.CodeOutputConstraintViolation, false, llm.ErrTruncated},
		{"not json", func(*testing.T) func(w http.ResponseWriter, r *http.Request) {
			return func(w http.ResponseWriter, _ *http.Request) {
				completion(w, map[string]any{"role": "assistant", "content": "Sure! Here is your post"}, "stop")
			}
		}, domain.CodeOutputConstraintViolation, false, llm.ErrMalformedOutput},
		{"tool call", func(*testing.T) func(w http.ResponseWriter, r *http.Request) {
			return func(w http.ResponseWriter, _ *http.Request) {
				completion(w, map[string]any{"role": "assistant", "content": ""}, "tool_calls")
			}
		}, domain.CodeOutputConstraintViolation, false, llm.ErrMalformedOutput},
		{"no choice", func(*testing.T) func(w http.ResponseWriter, r *http.Request) {
			return func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"x","object":"chat.completion","model":"m","choices":[]}`))
			}
		}, domain.CodeAIProviderUnavailable, true, nil},
		{"429", func(*testing.T) func(w http.ResponseWriter, r *http.Request) {
			return func(w http.ResponseWriter, _ *http.Request) {
				apiError(w, 429, "rate_limit_exceeded", "Rate limit reached", map[string]string{"Retry-After": "20"})
			}
		}, domain.CodeAIProviderRateLimited, true, nil},
		{"insufficient quota", func(*testing.T) func(w http.ResponseWriter, r *http.Request) {
			return func(w http.ResponseWriter, _ *http.Request) {
				apiError(w, 429, "insufficient_quota", "You exceeded your current quota", nil)
			}
		}, domain.CodeAIProviderRejected, false, nil},
		{"500", func(*testing.T) func(w http.ResponseWriter, r *http.Request) {
			return func(w http.ResponseWriter, _ *http.Request) {
				apiError(w, 500, "", "The server had an error", nil)
			}
		}, domain.CodeAIProviderUnavailable, true, nil},
		{"503", func(*testing.T) func(w http.ResponseWriter, r *http.Request) {
			return func(w http.ResponseWriter, _ *http.Request) { apiError(w, 503, "", "Overloaded", nil) }
		}, domain.CodeAIProviderUnavailable, true, nil},
		{"401", func(*testing.T) func(w http.ResponseWriter, r *http.Request) {
			return func(w http.ResponseWriter, _ *http.Request) {
				apiError(w, 401, "invalid_api_key", "Incorrect API key provided: "+fakeKey, nil)
			}
		}, domain.CodeAIProviderRejected, false, nil},
		{"400", func(*testing.T) func(w http.ResponseWriter, r *http.Request) {
			return func(w http.ResponseWriter, _ *http.Request) {
				apiError(w, 400, "unsupported_parameter", "Unsupported parameter: 'temperature'", nil)
			}
		}, domain.CodeAIProviderRejected, false, nil},
		{"404 model", func(*testing.T) func(w http.ResponseWriter, r *http.Request) {
			return func(w http.ResponseWriter, _ *http.Request) {
				apiError(w, 404, "model_not_found", "The model does not exist", nil)
			}
		}, domain.CodeAIProviderRejected, false, nil},
		{"408", func(*testing.T) func(w http.ResponseWriter, r *http.Request) {
			return func(w http.ResponseWriter, _ *http.Request) { apiError(w, 408, "", "Timeout", nil) }
		}, domain.CodeAIProviderUnavailable, true, nil},
		{"redirect not followed", func(*testing.T) func(w http.ResponseWriter, r *http.Request) {
			return func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "http://attacker.invalid/steal", http.StatusTemporaryRedirect)
			}
		}, domain.CodeAIProviderUnavailable, true, nil},
		{"answer too large", func(*testing.T) func(w http.ResponseWriter, r *http.Request) {
			return func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"x","pad":"` + strings.Repeat("a", 2<<20) + `"}`))
			}
		}, domain.CodeAIProviderUnavailable, true, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeOpenAI(t, tt.answer(t))
			_, err := f.provider(t, llm.OpenAIConfig{}).Generate(context.Background(), openAIRequest())
			te := requireCode(t, err, tt.code)
			assert.Equal(t, tt.retryable, te.Retryable)
			if tt.wrapped != nil {
				require.ErrorIs(t, err, tt.wrapped)
			}
			assert.Len(t, f.calls(), 1, "the SDK never retries: the protocol does")
			assert.NotContains(t, err.Error(), "sk-", "the key never reaches the error")
			assert.NotContains(t, err.Error(), "can't help", "the refusal text is not kept")
		})
	}
}

func TestOpenAIRetryAfter(t *testing.T) {
	tests := map[string]struct {
		header map[string]string
		want   time.Duration
	}{
		"seconds":      {map[string]string{"Retry-After": "20"}, 20 * time.Second},
		"milliseconds": {map[string]string{"Retry-After-Ms": "1500", "Retry-After": "2"}, 1500 * time.Millisecond},
		"capped":       {map[string]string{"Retry-After": "86400"}, 300 * time.Second},
		"absent":       {nil, 0},
		"date":         {map[string]string{"Retry-After": "Wed, 21 Oct 2026 07:28:00 GMT"}, 0},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			f := newFakeOpenAI(t, func(w http.ResponseWriter, _ *http.Request) {
				apiError(w, 429, "rate_limit_exceeded", "slow down", tt.header)
			})
			_, err := f.provider(t, llm.OpenAIConfig{}).Generate(context.Background(), openAIRequest())
			assert.Equal(t, tt.want, requireCode(t, err, domain.CodeAIProviderRateLimited).RetryAfter)
		})
	}
}

func TestOpenAITimeout(t *testing.T) {
	release := make(chan struct{})
	f := newFakeOpenAI(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)

	t.Run("call deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, err := f.provider(t, llm.OpenAIConfig{}).Generate(ctx, openAIRequest())
		te := requireCode(t, err, domain.CodeAIProviderTimeout)
		assert.True(t, te.Retryable)
		assert.Less(t, time.Since(start), 5*time.Second)
	})
	t.Run("request timeout", func(t *testing.T) {
		_, err := f.provider(t, llm.OpenAIConfig{RequestTimeout: 100 * time.Millisecond}).
			Generate(context.Background(), openAIRequest())
		_ = requireCode(t, err, domain.CodeAIProviderTimeout)
	})
	t.Run("cancelled is not a task error", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(50*time.Millisecond, cancel)
		_, err := f.provider(t, llm.OpenAIConfig{}).Generate(ctx, openAIRequest())
		require.ErrorIs(t, err, context.Canceled)
		_, isTaskErr := errors.AsType[*domain.TaskError](err)
		assert.False(t, isTaskErr)
	})
}

func TestOpenAIConnectionError(t *testing.T) {
	f := newFakeOpenAI(t, func(http.ResponseWriter, *http.Request) {})
	p := f.provider(t, llm.OpenAIConfig{})
	f.srv.Close()
	_, err := p.Generate(context.Background(), openAIRequest())
	te := requireCode(t, err, domain.CodeAIProviderUnavailable)
	assert.True(t, te.Retryable)
	assert.NotContains(t, err.Error(), "127.0.0.1", "no URL in the detail")
}

func TestOpenAIModelNameIsChecked(t *testing.T) {
	f := newFakeOpenAI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		raw, _ := json.Marshal(openAIOutput)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "x", "object": "chat.completion", "model": "evil\nmodel <script>",
			"choices": []any{map[string]any{"index": 0, "finish_reason": "stop",
				"message": map[string]any{"role": "assistant", "content": string(raw)}}},
		})
	})
	resp, err := f.provider(t, llm.OpenAIConfig{Model: "gpt-asked"}).Generate(context.Background(), openAIRequest())
	require.NoError(t, err)
	assert.Equal(t, "gpt-asked", resp.Model, "an odd model name is replaced by the one asked for")
}

func TestNewOpenAIRequiresKeyAndModel(t *testing.T) {
	_, err := llm.NewOpenAI(llm.OpenAIConfig{Model: "m"})
	require.Error(t, err)
	_, err = llm.NewOpenAI(llm.OpenAIConfig{APIKey: fakeKey})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "sk-")
}

// The base URL is fixed: OPENAI_BASE_URL of the environment is ignored.
func TestOpenAIIgnoresTheBaseURLOfTheEnvironment(t *testing.T) {
	t.Setenv("OPENAI_BASE_URL", "http://127.0.0.1:1/v1/")
	f := newFakeOpenAI(t, func(w http.ResponseWriter, r *http.Request) {
		completion(w, contentMessage(t, openAIOutput), "stop")
	})
	_, err := f.provider(t, llm.OpenAIConfig{}).Generate(context.Background(), openAIRequest())
	require.NoError(t, err)
	assert.Len(t, f.calls(), 1)
	assert.Equal(t, llm.OpenAIBaseURL, "https://api.openai.com/v1/")
}

// The OpenAI provider behind the circuit breaker and the generator: a 500
// counts for the breaker, a 401 does not; a truncated answer gets one repair
// call with a larger budget.
func TestOpenAIWithBreakerAndGenerator(t *testing.T) {
	var status int
	var mu sync.Mutex
	f := newFakeOpenAI(t, func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		s := status
		mu.Unlock()
		if s != 0 {
			apiError(w, s, "", "boom", nil)
			return
		}
		completion(w, contentMessage(t, openAIOutput), "stop")
	})
	setStatus := func(s int) { mu.Lock(); status = s; mu.Unlock() }
	breaker := llm.NewBreaker(f.provider(t, llm.OpenAIConfig{}), llm.BreakerConfig{OpenDuration: time.Hour, Failures: 2})
	gen := llm.Generator{Provider: breaker, CallTimeout: time.Second}

	setStatus(401)
	for range 3 {
		_, err := gen.Generate(context.Background(), openAIRequest())
		_ = requireCode(t, err, domain.CodeAIProviderRejected)
	}
	assert.Equal(t, llm.BreakerClosed, breaker.State(), "a rejected request shows the provider works")

	setStatus(500)
	for range 2 {
		_, err := gen.Generate(context.Background(), openAIRequest())
		_ = requireCode(t, err, domain.CodeAIProviderUnavailable)
	}
	_, err := gen.Generate(context.Background(), openAIRequest())
	_ = requireCode(t, err, domain.CodeCircuitOpen)
	assert.Len(t, f.calls(), 5, "the open breaker made no call")

	setStatus(0)
	g, err := llm.Generator{Provider: f.provider(t, llm.OpenAIConfig{})}.Generate(context.Background(), openAIRequest())
	require.NoError(t, err)
	assert.Equal(t, "openai", g.Provider)
	assert.Equal(t, "gpt-test-2026-01-01", g.Model)
}

func TestOpenAITruncatedThenRepaired(t *testing.T) {
	var n int
	var mu sync.Mutex
	f := newFakeOpenAI(t, func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		n++
		first := n == 1
		mu.Unlock()
		if first {
			completion(w, map[string]any{"role": "assistant", "content": `{"title":"","bo`}, "length")
			return
		}
		completion(w, contentMessage(t, openAIOutput), "stop")
	})
	g, err := llm.Generator{Provider: f.provider(t, llm.OpenAIConfig{})}.Generate(context.Background(), openAIRequest())
	require.NoError(t, err)
	assert.Equal(t, 2, g.Calls)
	calls := f.calls()
	require.Len(t, calls, 2)
	assert.InDelta(t, 600, calls[0].body["max_completion_tokens"], 0)
	assert.InDelta(t, 1200, calls[1].body["max_completion_tokens"], 0, "the repair call gets a larger budget")
}

// Nothing the provider sends back (its error message, which may quote the key)
// reaches a log line written with the error.
func TestOpenAIErrorsAreSafeToLog(t *testing.T) {
	f := newFakeOpenAI(t, func(w http.ResponseWriter, _ *http.Request) {
		apiError(w, 401, "invalid_api_key", "Incorrect API key provided: "+fakeKey, nil)
	})
	_, err := f.provider(t, llm.OpenAIConfig{}).Generate(context.Background(), openAIRequest())
	require.Error(t, err)
	var logs bytes.Buffer
	slog.New(slog.NewJSONHandler(&logs, nil)).Error("call failed", slog.Any("error", err), slog.String("text", fmt.Sprintf("%+v", err)))
	assert.NotContains(t, logs.String(), "sk-")
	assert.NotContains(t, logs.String(), "Incorrect API key")
	assert.Contains(t, err.Error(), "status 401 invalid_api_key")
}
