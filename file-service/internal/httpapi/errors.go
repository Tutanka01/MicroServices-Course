package httpapi

import (
	"encoding/json"
	"net/http"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
	"github.com/Tutanka01/MicroServices-Course/file-service/internal/observability/logging"
)

// codeMethodNotAllowed is not a domain code: only the router answers 405.
const codeMethodNotAllowed domain.Code = "METHOD_NOT_ALLOWED"

// Errors of the router itself, for unknown routes and methods.
var (
	errRouteNotFound    = &domain.Error{Code: domain.CodeNotFound, Message: "Resource not found."}
	errMethodNotAllowed = &domain.Error{Code: codeMethodNotAllowed, Message: "Method not allowed on this resource."}
)

// statusByCode maps each error code to its HTTP status (plan §3.1).
var statusByCode = map[domain.Code]int{
	domain.CodeValidation:         http.StatusBadRequest,
	domain.CodeChecksumMismatch:   http.StatusBadRequest,
	domain.CodeInvalidToken:       http.StatusUnauthorized,
	domain.CodeInsufficientRole:   http.StatusForbidden,
	domain.CodeNotFound:           http.StatusNotFound,
	codeMethodNotAllowed:          http.StatusMethodNotAllowed,
	domain.CodeConflict:           http.StatusConflict,
	domain.CodeLengthRequired:     http.StatusLengthRequired,
	domain.CodeFileTooLarge:       http.StatusRequestEntityTooLarge,
	domain.CodeUnsupportedType:    http.StatusUnsupportedMediaType,
	domain.CodeServiceUnavailable: http.StatusServiceUnavailable,
	domain.CodeInternal:           http.StatusInternalServerError,
}

// retryAfterSeconds is sent with every 503: MinIO or SQLite should be back soon.
const retryAfterSeconds = "5"

// errorEnvelope is the error body shared with the campaign-manager (SAD §3.3).
type errorEnvelope struct {
	Error         errorDetail `json:"error"`
	CorrelationID string      `json:"correlationId,omitempty"`
}

type errorDetail struct {
	Code    domain.Code `json:"code"`
	Message string      `json:"message"`
}

// WriteError answers with the JSON error envelope of plan §3.1.
//
// A *domain.Error (wrapped or not) gives the status and the user-safe message.
// Any other error becomes 500 INTERNAL_ERROR with a generic message; its real
// text only goes to the logs. Nothing must have been written to w yet.
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	e := domain.AsError(err)
	status, ok := statusByCode[e.Code]
	if !ok {
		e, status = domain.ErrInternal, http.StatusInternalServerError
	}

	// The handler may not have read the request body. net/http would then read
	// it (up to 256 KiB) before sending the answer, without any deadline: a
	// client that announces a body and sends nothing would hold the connection
	// and its goroutine for ever. Closing the connection after the answer
	// skips that read.
	if r.ContentLength != 0 {
		w.Header().Set("Connection", "close")
	}

	logger := logging.FromContext(r.Context())
	switch status {
	case http.StatusUnauthorized:
		// Same header as the campaign-manager: tells the client which scheme to use.
		w.Header().Set("WWW-Authenticate", "Bearer")
	case http.StatusInternalServerError:
		logger.ErrorContext(r.Context(), "request failed", logging.Err(err))
	case http.StatusServiceUnavailable:
		logger.WarnContext(r.Context(), "dependency unavailable", logging.Err(err))
		w.Header().Set("Retry-After", retryAfterSeconds)
	}

	writeJSON(w, status, errorEnvelope{
		Error:         errorDetail{Code: e.Code, Message: e.Message},
		CorrelationID: CorrelationID(r.Context()),
	})
}

// writeJSON writes v as the JSON body of the response.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	// An encoding error here means the client went away: nothing left to do.
	_ = json.NewEncoder(w).Encode(v)
}
