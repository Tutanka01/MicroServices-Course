package domain_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/domain"
)

func TestCodes(t *testing.T) {
	retryable := map[domain.Code]bool{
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
	internal := domain.CodeInternalError.Message()
	for code, want := range retryable {
		assert.Equal(t, want, code.Retryable(), code)
		if code != domain.CodeInternalError {
			assert.NotEqual(t, internal, code.Message(), "%s has no message of its own", code)
		}
	}
}

func TestUnknownCodeBehavesAsInternalError(t *testing.T) {
	code := domain.Code("SOMETHING_ELSE")
	assert.True(t, code.Retryable())
	assert.Equal(t, domain.CodeInternalError.Message(), code.Message())
}

func TestTaskError(t *testing.T) {
	cause := errors.New("connection refused")
	te := domain.NewError(domain.CodeDependencyUnavailable, cause)

	assert.True(t, te.Retryable)
	assert.Equal(t, "DEPENDENCY_UNAVAILABLE: connection refused", te.Error())
	assert.ErrorIs(t, te, cause)
	assert.Equal(t, "INPUT_NOT_FOUND", domain.NewError(domain.CodeInputNotFound, nil).Error())
}

func TestAsTaskError(t *testing.T) {
	te := domain.NewError(domain.CodeInputNotFound, nil)
	assert.Same(t, te, domain.AsTaskError(fmt.Errorf("fetch guideline: %w", te)))

	cause := errors.New("boom")
	got := domain.AsTaskError(cause)
	assert.Equal(t, domain.CodeInternalError, got.Code)
	assert.True(t, got.Retryable)
	assert.ErrorIs(t, got, cause)
}
