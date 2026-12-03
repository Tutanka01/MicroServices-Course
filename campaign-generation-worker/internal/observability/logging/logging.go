// Package logging builds the worker's structured JSON logger (SAD Table 14).
//
// Every line carries the static fields service, replica and version; time is
// emitted as "timestamp" (RFC 3339, UTC, milliseconds) and msg as "message".
// Loki should only use service, level and replica as labels; the rest is queried
// with `| json`.
//
// Never log prompts, completions, brand or guideline content, filenames, headers
// or upstream bodies: IDs, codes and durations only.
package logging

import (
	"context"
	"io"
	"log/slog"
	"time"
)

// Keys shared by all log lines. Per-task keys are listed here so that every
// package spells them the same way.
const (
	KeyTimestamp = "timestamp"
	KeyMessage   = "message"
	KeyService   = "service"
	KeyReplica   = "replica"
	KeyVersion   = "version"

	KeyEvent         = "event"
	KeyCorrelationID = "correlationId"
	KeyCompanyID     = "companyId"
	KeyJobID         = "jobId"
	KeyTaskID        = "taskId"
	KeyMessageID     = "messageId"
	KeyAttempt       = "attempt"
	KeyDurationMs    = "durationMs"
	KeyError         = "error"
)

// timestampLayout is RFC 3339 with a fixed millisecond precision.
const timestampLayout = "2006-01-02T15:04:05.000Z07:00"

// Options describes the logger to build.
type Options struct {
	Level   slog.Leveler
	Service string
	Replica string
	Version string
}

// New returns a JSON logger writing to w with the static fields attached.
func New(w io.Writer, opts Options) *slog.Logger {
	h := slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level:       opts.Level,
		ReplaceAttr: replaceAttr,
	})
	return slog.New(h).With(
		slog.String(KeyService, opts.Service),
		slog.String(KeyReplica, opts.Replica),
		slog.String(KeyVersion, opts.Version),
	)
}

// replaceAttr renames the built-in keys and normalises the time to UTC.
func replaceAttr(groups []string, a slog.Attr) slog.Attr {
	if len(groups) > 0 {
		return a
	}
	switch a.Key {
	case slog.TimeKey:
		if t, ok := a.Value.Any().(time.Time); ok {
			return slog.String(KeyTimestamp, t.UTC().Format(timestampLayout))
		}
	case slog.MessageKey:
		a.Key = KeyMessage
	}
	return a
}

// Event returns the "event" attribute; events are a closed set (implementation plan §8.1).
func Event(name string) slog.Attr { return slog.String(KeyEvent, name) }

// Err returns the "error" attribute. Callers must make sure err does not carry
// secrets or upstream bodies.
func Err(err error) slog.Attr { return slog.Any(KeyError, err) }

type ctxKey struct{}

// WithLogger returns a copy of ctx carrying l.
func WithLogger(ctx context.Context, l *slog.Logger) context.Context {
	return context.WithValue(ctx, ctxKey{}, l)
}

// FromContext returns the logger stored in ctx, or slog.Default() if there is none.
func FromContext(ctx context.Context) *slog.Logger {
	if l, ok := ctx.Value(ctxKey{}).(*slog.Logger); ok && l != nil {
		return l
	}
	return slog.Default()
}

// With returns a copy of ctx whose logger has the given attributes added, and
// that logger. Typical use: attach the task IDs once per delivery.
func With(ctx context.Context, args ...any) (context.Context, *slog.Logger) {
	l := FromContext(ctx).With(args...)
	return WithLogger(ctx, l), l
}

type correlationKey struct{}

// WithCorrelationID returns a copy of ctx carrying the correlation ID of the
// task, so that outgoing HTTP calls can send it (X-Correlation-ID).
func WithCorrelationID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, correlationKey{}, id)
}

// CorrelationID returns the correlation ID stored in ctx, or "" if there is none.
func CorrelationID(ctx context.Context) string {
	id, _ := ctx.Value(correlationKey{}).(string)
	return id
}
