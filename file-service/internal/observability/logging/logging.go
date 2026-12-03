// Package logging builds the File Service JSON logger (SAD §4.5, plan §7).
//
// Every line carries "timestamp" (RFC 3339, UTC, milliseconds), "level",
// "service" and "msg". Request-scoped fields (correlationId, companyId,
// fileId…) are attached once to a logger stored in the context.
//
// Never log the query string (it can hold a download token), the Authorization
// header or file content: IDs, codes and durations only.
package logging

import (
	"context"
	"io"
	"log/slog"
	"time"
)

// Keys shared by all log lines, so that every package spells them the same way.
const (
	KeyTimestamp = "timestamp"
	KeyService   = "service"

	KeyEvent         = "event"
	KeyCorrelationID = "correlationId"
	KeyCompanyID     = "companyId"
	KeyFileID        = "fileId"
	KeyTaskID        = "taskId"
	KeyUserID        = "userId"
	KeyKind          = "kind"
	KeySizeBytes     = "sizeBytes"
	KeyMethod        = "method"
	KeyRoute         = "route"
	KeyStatus        = "status"
	KeyDurationMs    = "durationMs"
	KeyError         = "error"
)

// timestampLayout is RFC 3339 with a fixed millisecond precision.
const timestampLayout = "2006-01-02T15:04:05.000Z07:00"

// Options describes the logger to build.
type Options struct {
	Level   slog.Leveler
	Service string
}

// New returns a JSON logger writing to w, with the service name on every line.
func New(w io.Writer, opts Options) *slog.Logger {
	h := slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level:       opts.Level,
		ReplaceAttr: replaceAttr,
	})
	return slog.New(h).With(slog.String(KeyService, opts.Service))
}

// replaceAttr renames the built-in time key and normalises the time to UTC.
func replaceAttr(groups []string, a slog.Attr) slog.Attr {
	if len(groups) == 0 && a.Key == slog.TimeKey {
		if t, ok := a.Value.Any().(time.Time); ok {
			return slog.String(KeyTimestamp, t.UTC().Format(timestampLayout))
		}
	}
	return a
}

// Event returns the "event" attribute (for example "file_downloaded").
func Event(name string) slog.Attr { return slog.String(KeyEvent, name) }

// Err returns the "error" attribute. Callers must make sure err does not carry
// secrets or tokens.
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
// that logger. Typical use: attach companyId and fileId once they are known.
func With(ctx context.Context, args ...any) (context.Context, *slog.Logger) {
	l := FromContext(ctx).With(args...)
	return WithLogger(ctx, l), l
}
