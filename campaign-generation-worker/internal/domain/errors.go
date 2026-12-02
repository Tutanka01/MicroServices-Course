package domain

import (
	"errors"
	"time"
)

// Code is a task error code, reported in task.failed results (docs/design.md).
type Code string

// Error codes.
const (
	CodeInvalidMessage            Code = "INVALID_MESSAGE"
	CodeUnsupportedAssetKind      Code = "UNSUPPORTED_ASSET_KIND"
	CodeInputNotFound             Code = "INPUT_NOT_FOUND"
	CodeInputTooLarge             Code = "INPUT_TOO_LARGE"
	CodeTenantMismatch            Code = "TENANT_MISMATCH"
	CodeGuidelineVersionMismatch  Code = "GUIDELINE_VERSION_MISMATCH"
	CodeAIProviderRejected        Code = "AI_PROVIDER_REJECTED"
	CodeAIContentRefused          Code = "AI_CONTENT_REFUSED"
	CodeOutputConstraintViolation Code = "OUTPUT_CONSTRAINT_VIOLATION"
	CodeAIProviderTimeout         Code = "AI_PROVIDER_TIMEOUT"
	CodeAIProviderRateLimited     Code = "AI_PROVIDER_RATE_LIMITED"
	CodeAIProviderUnavailable     Code = "AI_PROVIDER_UNAVAILABLE"
	CodeCircuitOpen               Code = "CIRCUIT_OPEN"
	CodeDependencyUnavailable     Code = "DEPENDENCY_UNAVAILABLE"
	CodeInternalError             Code = "INTERNAL_ERROR"
)

type codeInfo struct {
	retryable bool
	// message is shown to the user: it is constant and never contains details.
	message string
}

var codeInfos = map[Code]codeInfo{
	CodeInvalidMessage:            {false, "The task message is invalid."},
	CodeUnsupportedAssetKind:      {false, "This asset type is not supported for this channel."},
	CodeInputNotFound:             {false, "A required input was not found."},
	CodeInputTooLarge:             {false, "An input is larger than allowed."},
	CodeTenantMismatch:            {false, "An input does not belong to this company or campaign."},
	CodeGuidelineVersionMismatch:  {false, "The channel guideline version used by this job is not available."},
	CodeAIProviderRejected:        {false, "The text generation provider rejected the request."},
	CodeAIContentRefused:          {false, "The text generation provider refused to generate this content."},
	CodeOutputConstraintViolation: {false, "The generated text does not follow the channel format rules."},
	CodeAIProviderTimeout:         {true, "The generation provider did not respond in time."},
	CodeAIProviderRateLimited:     {true, "The text generation provider is limiting requests."},
	CodeAIProviderUnavailable:     {true, "The text generation provider is unavailable."},
	CodeCircuitOpen:               {true, "The text generation provider is paused after repeated failures."},
	CodeDependencyUnavailable:     {true, "An internal service is unavailable."},
	CodeInternalError:             {true, "An unexpected error occurred."},
}

// Retryable reports whether an error with this code is retried by default.
// Unknown codes are treated as INTERNAL_ERROR.
func (c Code) Retryable() bool { return c.info().retryable }

// Message returns the constant, user-safe message of the code.
func (c Code) Message() string { return c.info().message }

func (c Code) info() codeInfo {
	if info, ok := codeInfos[c]; ok {
		return info
	}
	return codeInfos[CodeInternalError]
}

// TaskError is an error that ends a task attempt with a known code.
//
// Err holds the technical detail, for the logs only: it is never published.
type TaskError struct {
	Code      Code
	Retryable bool
	Err       error
	// RetryAfter is the wait asked by the provider (Retry-After header of an
	// AI_PROVIDER_RATE_LIMITED answer); zero when there is none. The next
	// retry waits at least this long.
	RetryAfter time.Duration
}

// NewError returns a TaskError with the default retry policy of code.
func NewError(code Code, err error) *TaskError {
	return &TaskError{Code: code, Retryable: code.Retryable(), Err: err}
}

func (e *TaskError) Error() string {
	if e.Err == nil {
		return string(e.Code)
	}
	return string(e.Code) + ": " + e.Err.Error()
}

func (e *TaskError) Unwrap() error { return e.Err }

// AsTaskError returns the TaskError found in err's chain, or wraps err as an
// INTERNAL_ERROR when there is none. err must not be nil.
func AsTaskError(err error) *TaskError {
	if te, ok := errors.AsType[*TaskError](err); ok {
		return te
	}
	return NewError(CodeInternalError, err)
}
