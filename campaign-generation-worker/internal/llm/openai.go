package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/shared"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

// OpenAIBaseURL is the only endpoint of the openai provider (no SSRF through
// the configuration: OPENAI_BASE_URL is ignored). Tests replace it.
const OpenAIBaseURL = "https://api.openai.com/v1/"

// Limits of an OpenAI answer.
const (
	// openAIMaxResponseBytes bounds the HTTP body read from OpenAI.
	openAIMaxResponseBytes = 1 << 20
	// openAIMaxContentBytes bounds the JSON text of the output (64 Ki
	// characters of up to 4 bytes).
	openAIMaxContentBytes = 4 * maxOutputChars
	// maxRetryAfter caps the wait asked by OpenAI (the longest retry tier).
	maxRetryAfter = 300 * time.Second
)

// outputSchemaName names the Structured Outputs schema in the request.
const outputSchemaName = "campaign_text_asset"

// OpenAIConfig configures the OpenAI provider.
type OpenAIConfig struct {
	// APIKey is sent as the bearer token; it is never logged.
	APIKey string
	// Model is the model asked for (GW_OPENAI_MODEL).
	Model string
	// Temperature is sent when set; nil leaves the model default (some
	// reasoning models refuse the parameter).
	Temperature *float64
	// RequestTimeout bounds each HTTP request (config.LLMTimeout); the
	// context of the call bounds it too.
	RequestTimeout time.Duration
	// BaseURL replaces OpenAIBaseURL (tests only).
	BaseURL string
	// Transport replaces the HTTP transport (tests only).
	Transport http.RoundTripper
}

// OpenAI is the real provider: OpenAI Chat Completions with strict
// Structured Outputs (docs/design.md §4.1).
//
// The SDK never retries (the processing protocol does, with its own delays
// and the circuit breaker), requests are sent with store=false and n=1, and
// redirects are not followed. Errors are mapped to the codes of
// docs/design.md §6; their text holds the HTTP status and the OpenAI error
// code at most, never the provider's message, a body, a prompt or the key.
type OpenAI struct {
	client      openai.Client
	model       string
	temperature *float64
}

var _ Provider = (*OpenAI)(nil)

// NewOpenAI returns the OpenAI provider.
func NewOpenAI(cfg OpenAIConfig) (*OpenAI, error) {
	if cfg.APIKey == "" || cfg.Model == "" {
		return nil, errors.New("openai provider: API key and model are required")
	}
	baseURL := cfg.BaseURL
	if baseURL == "" {
		baseURL = OpenAIBaseURL
	}
	transport := cfg.Transport
	if transport == nil {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.TLSHandshakeTimeout = 10 * time.Second
		transport = t
	}
	httpClient := &http.Client{
		Transport: limitedBodyTransport{next: transport, max: openAIMaxResponseBytes},
		// A redirect is answered as is (never followed with the key).
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	opts := []option.RequestOption{
		// Given last, they win over the OPENAI_* variables the SDK reads.
		option.WithBaseURL(baseURL),
		option.WithAPIKey(cfg.APIKey),
		option.WithHTTPClient(httpClient),
		option.WithMaxRetries(0),
	}
	if cfg.RequestTimeout > 0 {
		opts = append(opts, option.WithRequestTimeout(cfg.RequestTimeout))
	}
	return &OpenAI{client: openai.NewClient(opts...), model: cfg.Model, temperature: cfg.Temperature}, nil
}

// Name implements Provider.
func (o *OpenAI) Name() string { return "openai" }

// Generate implements Provider.
func (o *OpenAI) Generate(ctx context.Context, req Request) (Response, error) {
	params := openai.ChatCompletionNewParams{
		Model: o.model,
		Messages: []openai.ChatCompletionMessageParamUnion{
			openai.SystemMessage(req.System),
			openai.UserMessage(req.User),
		},
		MaxCompletionTokens: openai.Int(int64(req.MaxTokens)),
		N:                   openai.Int(1),
		Store:               openai.Bool(false),
		ResponseFormat: openai.ChatCompletionNewParamsResponseFormatUnion{
			OfJSONSchema: &shared.ResponseFormatJSONSchemaParam{
				JSONSchema: shared.ResponseFormatJSONSchemaJSONSchemaParam{
					Name:   outputSchemaName,
					Strict: openai.Bool(true),
					Schema: OutputSchema(),
				},
			},
		},
	}
	if o.temperature != nil {
		params.Temperature = openai.Float(*o.temperature)
	}

	completion, err := o.client.Chat.Completions.New(ctx, params)
	if err != nil {
		return Response{}, openAIError(ctx, err)
	}
	if len(completion.Choices) == 0 {
		return Response{}, providerError(domain.CodeAIProviderUnavailable, "openai: answer without a choice")
	}
	choice := completion.Choices[0]
	msg := choice.Message
	switch {
	case msg.Refusal != "", choice.FinishReason == "content_filter":
		// The refusal text is the model's: it is not kept.
		return Response{}, providerError(domain.CodeAIContentRefused, "openai: refusal (finish_reason %.32q)", choice.FinishReason)
	case choice.FinishReason == "length":
		return Response{}, outputError(ErrTruncated, "openai finish_reason=length")
	case choice.FinishReason != "stop":
		return Response{}, outputError(ErrMalformedOutput, fmt.Sprintf("openai finish_reason=%.32q", choice.FinishReason))
	case len(msg.Content) > openAIMaxContentBytes:
		return Response{}, outputError(ErrMalformedOutput, fmt.Sprintf("openai content of %d bytes", len(msg.Content)))
	}
	var out Output
	if err := json.Unmarshal([]byte(msg.Content), &out); err != nil {
		// The decoding error may quote the output: not kept.
		return Response{}, outputError(ErrMalformedOutput, "openai content is not the output object")
	}
	return Response{
		Output: out,
		Model:  safeModelName(completion.Model, o.model),
		Usage: Usage{
			InputTokens:  int(completion.Usage.PromptTokens),
			OutputTokens: int(completion.Usage.CompletionTokens),
		},
	}, nil
}

// openAIError maps an error of the SDK (docs/design.md §6).
func openAIError(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return fmt.Errorf("openai: %w", context.Canceled)
	}
	var apiErr *openai.Error
	if errors.As(err, &apiErr) {
		return statusError(apiErr)
	}
	var nerr net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &nerr) && nerr.Timeout() {
		return providerError(domain.CodeAIProviderTimeout, "openai: timeout")
	}
	if errors.Is(err, errResponseTooLarge) {
		return providerError(domain.CodeAIProviderUnavailable, "openai: answer over %d bytes", openAIMaxResponseBytes)
	}
	// Connection errors (url.Error) repeat the URL and may say more than
	// needed: only their kind is kept.
	return providerError(domain.CodeAIProviderUnavailable, "openai: connection error")
}

// errorCodePattern accepts the OpenAI error codes ("insufficient_quota",
// "invalid_api_key"…); anything else is dropped from the detail.
var errorCodePattern = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)

// statusError maps an answer with an error status. The provider's message is
// never kept: it may quote the key ("Incorrect API key provided: sk-…").
func statusError(e *openai.Error) *domain.TaskError {
	code := ""
	if errorCodePattern.MatchString(e.Code) {
		code = " " + e.Code
	}
	detail := fmt.Sprintf("openai: status %d%s", e.StatusCode, code)
	switch s := e.StatusCode; {
	case s == http.StatusTooManyRequests && e.Code == "insufficient_quota":
		// Out of credits: retrying cannot help.
		return providerError(domain.CodeAIProviderRejected, "%s", detail)
	case s == http.StatusTooManyRequests:
		te := providerError(domain.CodeAIProviderRateLimited, "%s", detail)
		if e.Response != nil {
			te.RetryAfter = retryAfter(e.Response.Header)
		}
		return te
	case s == http.StatusRequestTimeout, s == http.StatusConflict, s >= 500:
		return providerError(domain.CodeAIProviderUnavailable, "%s", detail)
	case s >= 400:
		// 400, 401, 403, 404, 422…: the same request gets the same answer.
		return providerError(domain.CodeAIProviderRejected, "%s", detail)
	default:
		// 3xx (redirects are not followed) or an unexpected status.
		return providerError(domain.CodeAIProviderUnavailable, "%s", detail)
	}
}

// retryAfter reads retry-after-ms or retry-after (seconds), capped at
// maxRetryAfter; 0 when absent or invalid.
func retryAfter(h http.Header) time.Duration {
	if ms, err := strconv.ParseFloat(h.Get("Retry-After-Ms"), 64); err == nil && ms > 0 {
		return min(time.Duration(ms*float64(time.Millisecond)), maxRetryAfter)
	}
	if s, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After"))); err == nil && s > 0 {
		return min(time.Duration(s)*time.Second, maxRetryAfter)
	}
	return 0
}

// modelNamePattern is what a model name looks like ("gpt-4o-2024-08-06").
var modelNamePattern = regexp.MustCompile(`^[A-Za-z0-9._:/-]{1,64}$`)

// safeModelName returns the model reported by OpenAI, or the one asked for
// when the answer holds something else: it ends up in logs and results.
func safeModelName(reported, asked string) string {
	if modelNamePattern.MatchString(reported) {
		return reported
	}
	return asked
}

// OutputSchema returns the strict JSON Schema of Output (docs/design.md §4.1):
// every property required, no other property. Optional fields are empty
// strings or empty lists.
func OutputSchema() map[string]any {
	str := map[string]any{"type": "string"}
	object := func(props ...string) map[string]any {
		p := make(map[string]any, len(props))
		for _, name := range props {
			p[name] = str
		}
		return map[string]any{
			"type":                 "object",
			"properties":           p,
			"required":             props,
			"additionalProperties": false,
		}
	}
	list := func(items any) map[string]any { return map[string]any{"type": "array", "items": items} }
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"title":        str,
			"body":         str,
			"hashtags":     list(str),
			"callToAction": str,
			"sections":     list(object("heading", "text")),
			"scenes":       list(object("visual", "voiceover", "onScreenText")),
		},
		"required":             []string{"title", "body", "hashtags", "callToAction", "sections", "scenes"},
		"additionalProperties": false,
	}
}

// errResponseTooLarge is the read error of an OpenAI answer over its limit.
var errResponseTooLarge = errors.New("response body over its size limit")

// limitedBodyTransport fails the read of a response body past max bytes.
type limitedBodyTransport struct {
	next http.RoundTripper
	max  int64
}

func (t limitedBodyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.next.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	resp.Body = &limitedBody{rc: resp.Body, left: t.max}
	return resp, nil
}

type limitedBody struct {
	rc   io.ReadCloser
	left int64
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.left <= 0 {
		// One byte more tells a body of exactly max bytes from a longer one.
		var one [1]byte
		if n, _ := b.rc.Read(one[:]); n > 0 {
			return 0, errResponseTooLarge
		}
		return b.rc.Read(p)
	}
	if int64(len(p)) > b.left {
		p = p[:b.left]
	}
	n, err := b.rc.Read(p)
	b.left -= int64(n)
	return n, err
}

func (b *limitedBody) Close() error { return b.rc.Close() }
