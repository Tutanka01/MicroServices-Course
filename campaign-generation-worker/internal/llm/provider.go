// Package llm generates the text assets: the provider interface and its
// implementations (simulator; OpenAI later), the circuit breaker around them,
// the prompt, the output checks, the repair policy and the Markdown rendering.
//
// Of the internal packages, it imports only domain.
package llm

import (
	"context"
	"errors"
	"fmt"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

// Provider generates one structured output from a prompt.
//
// Errors are *domain.TaskError with an AI_PROVIDER_* or AI_CONTENT_REFUSED
// code. Output problems carry OUTPUT_CONSTRAINT_VIOLATION and wrap ErrTruncated
// or ErrMalformedOutput, so that the caller can try a repair call.
//
// The caller bounds the call with the context deadline (config.LLMTimeout);
// a provider that runs out of time returns AI_PROVIDER_TIMEOUT. A cancelled
// context (shutdown) is not a task failure: the error wraps context.Canceled.
type Provider interface {
	Generate(ctx context.Context, req Request) (Response, error)
	// Name identifies the provider in logs and metrics ("simulated", "openai").
	Name() string
}

// Request is one call to the provider.
type Request struct {
	Channel domain.Channel
	Kind    domain.AssetKind
	// System holds the instructions; User holds the delimited data.
	System string
	User   string
	// MaxTokens caps the completion.
	MaxTokens int
	// Format holds the limits the output must meet. A real provider only sees
	// them through System; the simulator reads them to shape its output.
	Format domain.FormatSpec
}

// Response is the result of a successful call.
type Response struct {
	Output Output
	// Model is the model that answered, as reported by the provider.
	Model string
	Usage Usage
}

// Usage counts the tokens of one call.
type Usage struct {
	InputTokens  int
	OutputTokens int
}

// Output is the JSON object the model must return, the same for every kind
// (docs/design.md §4.1). Which fields are required depends on the kind; see
// Validate.
type Output struct {
	Title        string    `json:"title"`
	Body         string    `json:"body"`
	Hashtags     []string  `json:"hashtags"`
	CallToAction string    `json:"callToAction"`
	Sections     []Section `json:"sections"`
	Scenes       []Scene   `json:"scenes"`
}

// Section is one part of an article.
type Section struct {
	Heading string `json:"heading"`
	Text    string `json:"text"`
}

// Scene is one shot of a video script.
type Scene struct {
	Visual       string `json:"visual"`
	Voiceover    string `json:"voiceover"`
	OnScreenText string `json:"onScreenText"`
}

// Output problems. They are wrapped in an OUTPUT_CONSTRAINT_VIOLATION
// TaskError; a repair call may fix them.
var (
	// ErrTruncated means the model hit the token limit (finish_reason=length).
	ErrTruncated = errors.New("output truncated by the token limit")
	// ErrMalformedOutput means the output is not the expected JSON object.
	ErrMalformedOutput = errors.New("output is not the expected JSON object")
)

// maxTokens is the completion budget of each kind (design: token budgets).
var maxTokens = map[domain.AssetKind]int{
	domain.KindHashtags:        200,
	domain.KindMetaDescription: 200,
	domain.KindCaption:         400,
	domain.KindPost:            600,
	domain.KindVideoScript:     900,
	domain.KindArticle:         3000,
	domain.KindBlogArticle:     3000,
}

// MaxTokens returns the completion budget of kind.
func MaxTokens(kind domain.AssetKind) int {
	if n, ok := maxTokens[kind]; ok {
		return n
	}
	return 600
}

// providerError returns a TaskError for a provider failure.
func providerError(code domain.Code, format string, args ...any) *domain.TaskError {
	return domain.NewError(code, fmt.Errorf(format, args...))
}

// outputError returns the TaskError of an output problem that wraps cause.
func outputError(cause error, detail string) *domain.TaskError {
	return domain.NewError(domain.CodeOutputConstraintViolation, fmt.Errorf("%w: %s", cause, detail))
}
