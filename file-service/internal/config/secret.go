package config

import "log/slog"

// redacted is what a Secret prints, whatever the formatting path.
const redacted = "[redacted]"

// Secret holds a sensitive value (MinIO key, download-token secret).
//
// Every way of printing it returns a placeholder: fmt verbs (including %v and
// %+v on a struct that holds it, and %#v), JSON encoding and slog. The real
// value is only available through Reveal, so a leak needs an explicit call that
// shows up in review.
type Secret string

// Reveal returns the real value. Call it only where the value is handed to a client.
func (s Secret) Reveal() string { return string(s) }

// IsSet reports whether a value was provided.
func (s Secret) IsSet() bool { return s != "" }

// String implements fmt.Stringer.
func (s Secret) String() string { return redacted }

// GoString implements fmt.GoStringer (used by %#v).
func (s Secret) GoString() string { return `"` + redacted + `"` }

// MarshalJSON implements json.Marshaler.
func (s Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

// LogValue implements slog.LogValuer.
func (s Secret) LogValue() slog.Value { return slog.StringValue(redacted) }
