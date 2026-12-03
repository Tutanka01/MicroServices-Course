// Package domain holds the File Service vocabulary: file kinds and their rules,
// file states, identifiers, content checks and the error model.
//
// It is pure: no I/O, no HTTP, no database. Every other package depends on it.
package domain

import "errors"

// Code is a stable, machine-readable error code (SAD §3.3, Table 8).
type Code string

// Error codes. The HTTP layer maps each one to a status code.
const (
	CodeValidation         Code = "VALIDATION_ERROR"
	CodeChecksumMismatch   Code = "CHECKSUM_MISMATCH"
	CodeInvalidToken       Code = "INVALID_TOKEN"
	CodeInsufficientRole   Code = "INSUFFICIENT_ROLE"
	CodeNotFound           Code = "RESOURCE_NOT_FOUND"
	CodeConflict           Code = "CONFLICT"
	CodeLengthRequired     Code = "LENGTH_REQUIRED"
	CodeFileTooLarge       Code = "FILE_TOO_LARGE"
	CodeUnsupportedType    Code = "UNSUPPORTED_FILE_TYPE"
	CodeServiceUnavailable Code = "SERVICE_UNAVAILABLE"
	CodeInternal           Code = "INTERNAL_ERROR"
)

// Error is an error that can be shown to the caller as is.
//
// Message must be user-safe: no object keys, bucket names, SQL or internal
// details. Those go to the logs, wrapped around the *Error with fmt.Errorf("%w").
type Error struct {
	Code    Code
	Message string
}

func (e *Error) Error() string { return string(e.Code) + ": " + e.Message }

// Is makes errors.Is match on the code, so a fresh Invalid("...") matches ErrInvalid.
func (e *Error) Is(target error) bool {
	var t *Error
	return errors.As(target, &t) && t.Code == e.Code
}

// Sentinel errors, one per code, with a constant message. Use errors.Is to test them.
var (
	ErrInvalid            = &Error{CodeValidation, "The request is invalid."}
	ErrChecksumMismatch   = &Error{CodeChecksumMismatch, "The received content does not match X-Content-SHA256."}
	ErrInvalidToken       = &Error{CodeInvalidToken, "Invalid or missing token."}
	ErrInsufficientRole   = &Error{CodeInsufficientRole, "Your role does not allow this action."}
	ErrNotFound           = &Error{CodeNotFound, "File not found."}
	ErrUploadInProgress   = &Error{CodeConflict, "An upload with the same task, run and kind is in progress. Retry later."}
	ErrLengthRequired     = &Error{CodeLengthRequired, "Content-Length is required."}
	ErrFileTooLarge       = &Error{CodeFileTooLarge, "The file exceeds the size limit of its kind."}
	ErrUnsupportedType    = &Error{CodeUnsupportedType, "This content type is not allowed for this kind of file."}
	ErrContentMismatch    = &Error{CodeUnsupportedType, "The file content does not match its content type."}
	ErrServiceUnavailable = &Error{CodeServiceUnavailable, "The service is temporarily unavailable. Retry later."}
	ErrInternal           = &Error{CodeInternal, "An unexpected error occurred."}
)

// Invalid returns a validation error with a specific, user-safe message.
func Invalid(message string) *Error {
	return &Error{Code: CodeValidation, Message: message}
}

// AsError extracts the *Error of err. Unknown errors become ErrInternal, so a
// caller never shows an internal message by mistake.
func AsError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return ErrInternal
}
