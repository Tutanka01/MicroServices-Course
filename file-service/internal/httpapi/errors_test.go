package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/observability/logging"
)

// newTestLogger returns a JSON logger writing to buf, at debug level.
func newTestLogger(buf *bytes.Buffer) *slog.Logger {
	return logging.New(buf, logging.Options{Level: slog.LevelDebug, Service: "file-service"})
}

// decodeEnvelope parses an error body and fails the test if it is not one.
func decodeEnvelope(t *testing.T, body []byte) errorEnvelope {
	t.Helper()
	var env errorEnvelope
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&env); err != nil {
		t.Fatalf("body %q is not an error envelope: %v", body, err)
	}
	return env
}

func TestWriteError(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   domain.Code
		wantMsg    string
	}{
		{"validation", domain.ErrInvalid, 400, domain.CodeValidation, domain.ErrInvalid.Message},
		{"validation with message", domain.Invalid("run must be >= 1."), 400, domain.CodeValidation, "run must be >= 1."},
		{"checksum mismatch", domain.ErrChecksumMismatch, 400, domain.CodeChecksumMismatch, domain.ErrChecksumMismatch.Message},
		{"invalid token", domain.ErrInvalidToken, 401, domain.CodeInvalidToken, domain.ErrInvalidToken.Message},
		{"insufficient role", domain.ErrInsufficientRole, 403, domain.CodeInsufficientRole, domain.ErrInsufficientRole.Message},
		{"not found", domain.ErrNotFound, 404, domain.CodeNotFound, domain.ErrNotFound.Message},
		{"method not allowed", errMethodNotAllowed, 405, codeMethodNotAllowed, errMethodNotAllowed.Message},
		{"conflict", domain.ErrUploadInProgress, 409, domain.CodeConflict, domain.ErrUploadInProgress.Message},
		{"length required", domain.ErrLengthRequired, 411, domain.CodeLengthRequired, domain.ErrLengthRequired.Message},
		{"file too large", domain.ErrFileTooLarge, 413, domain.CodeFileTooLarge, domain.ErrFileTooLarge.Message},
		{"unsupported type", domain.ErrUnsupportedType, 415, domain.CodeUnsupportedType, domain.ErrUnsupportedType.Message},
		{"content mismatch", domain.ErrContentMismatch, 415, domain.CodeUnsupportedType, domain.ErrContentMismatch.Message},
		{"service unavailable", domain.ErrServiceUnavailable, 503, domain.CodeServiceUnavailable, domain.ErrServiceUnavailable.Message},
		{"internal", domain.ErrInternal, 500, domain.CodeInternal, domain.ErrInternal.Message},
		{"wrapped domain error", fmt.Errorf("get file_x: %w", domain.ErrNotFound), 404, domain.CodeNotFound, domain.ErrNotFound.Message},
		{"unknown error", errors.New("minio: bucket brightfield-files: connection refused"), 500, domain.CodeInternal, domain.ErrInternal.Message},
		{"unknown code", &domain.Error{Code: "TEAPOT", Message: "I'm a teapot."}, 500, domain.CodeInternal, domain.ErrInternal.Message},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			ctx := logging.WithLogger(WithCorrelationID(t.Context(), "corr-1"), newTestLogger(&logs))
			r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
			w := httptest.NewRecorder()

			WriteError(w, r, tt.err)

			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}
			if ct := w.Header().Get("Content-Type"); ct != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", ct)
			}
			wantRetry := ""
			if tt.wantStatus == http.StatusServiceUnavailable {
				wantRetry = "5"
			}
			if got := w.Header().Get("Retry-After"); got != wantRetry {
				t.Errorf("Retry-After = %q, want %q", got, wantRetry)
			}
			wantAuth := ""
			if tt.wantStatus == http.StatusUnauthorized {
				wantAuth = "Bearer"
			}
			if got := w.Header().Get("WWW-Authenticate"); got != wantAuth {
				t.Errorf("WWW-Authenticate = %q, want %q", got, wantAuth)
			}
			env := decodeEnvelope(t, w.Body.Bytes())
			if env.Error.Code != tt.wantCode || env.Error.Message != tt.wantMsg || env.CorrelationID != "corr-1" {
				t.Errorf("body = %+v, want {%s, %q} and correlationId corr-1", env, tt.wantCode, tt.wantMsg)
			}
		})
	}
}

// The real cause of a 500 goes to the logs, never to the client.
func TestWriteErrorLogsInternalCause(t *testing.T) {
	var logs bytes.Buffer
	ctx := logging.WithLogger(t.Context(), newTestLogger(&logs))
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	w := httptest.NewRecorder()

	WriteError(w, r, errors.New("sqlite: disk I/O error"))

	if strings.Contains(w.Body.String(), "sqlite") {
		t.Errorf("body reveals the internal error: %s", w.Body)
	}
	if !strings.Contains(logs.String(), `"error":"sqlite: disk I/O error"`) || !strings.Contains(logs.String(), `"level":"ERROR"`) {
		t.Errorf("the cause should be logged at error level: %s", logs.String())
	}
}

func TestWriteErrorWithoutCorrelationID(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	w := httptest.NewRecorder()

	WriteError(w, r, domain.ErrNotFound)

	if strings.Contains(w.Body.String(), "correlationId") {
		t.Errorf("an empty correlationId should be omitted: %s", w.Body)
	}
}
