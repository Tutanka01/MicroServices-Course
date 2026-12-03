package domain

import (
	"errors"
	"fmt"
	"io"
	"testing"
)

func TestErrorIsMatchesOnCode(t *testing.T) {
	wrapped := fmt.Errorf("upload %s: %w", "file_x", Invalid("campaignId is required."))

	if !errors.Is(wrapped, ErrInvalid) {
		t.Error("a wrapped Invalid(...) should match ErrInvalid")
	}
	if errors.Is(wrapped, ErrNotFound) {
		t.Error("a validation error should not match ErrNotFound")
	}
	if !errors.Is(ErrContentMismatch, ErrUnsupportedType) {
		t.Error("both errors share UNSUPPORTED_FILE_TYPE and should match")
	}
}

func TestAsError(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		wantCode Code
		wantMsg  string
	}{
		{"domain error", ErrNotFound, CodeNotFound, ErrNotFound.Message},
		{"wrapped domain error", fmt.Errorf("get: %w", ErrFileTooLarge), CodeFileTooLarge, ErrFileTooLarge.Message},
		{"specific validation message", Invalid("run must be >= 1."), CodeValidation, "run must be >= 1."},
		{"unknown error is hidden", fmt.Errorf("minio: bucket brightfield-files: %w", io.ErrUnexpectedEOF), CodeInternal, ErrInternal.Message},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := AsError(tt.err)
			if got.Code != tt.wantCode || got.Message != tt.wantMsg {
				t.Errorf("AsError() = {%s, %q}, want {%s, %q}", got.Code, got.Message, tt.wantCode, tt.wantMsg)
			}
		})
	}
}
