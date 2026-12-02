package domain

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxFilenameBytes bounds a stored filename.
const MaxFilenameBytes = 255

// SanitizeFilename turns a client-provided name into a display name that is safe
// in a database, a log line and a Content-Disposition header. It keeps only the
// last path element (after any `/` or `\`), replaces invalid UTF-8, control
// characters and `"` by `_`, trims spaces and dots at both ends, and cuts it to
// MaxFilenameBytes on a character boundary. It returns "" when nothing usable is
// left.
//
// The result is never used to build a storage path (D7).
func SanitizeFilename(name string) string {
	name = strings.ToValidUTF8(name, "_")
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '"' || r == utf8.RuneError {
			return '_'
		}
		return r
	}, name)
	name = strings.Trim(name, " .")
	if len(name) > MaxFilenameBytes {
		cut := MaxFilenameBytes
		for cut > 0 && !utf8.RuneStart(name[cut]) {
			cut--
		}
		name = strings.TrimRight(name[:cut], " .")
	}
	return name
}

// ContentDisposition returns an "attachment" Content-Disposition header value for
// a sanitised filename (RFC 6266): an ASCII fallback in filename= and the exact
// UTF-8 name in filename*= (RFC 5987). When filename is empty, fallback is used
// (for example the file identifier).
func ContentDisposition(filename, fallback string) string {
	if filename == "" {
		filename = fallback
	}
	ascii := strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' || r == '%' {
			return '_'
		}
		return r
	}, filename)
	return `attachment; filename="` + ascii + `"; filename*=UTF-8''` + encodeExtValue(filename)
}

// encodeExtValue percent-encodes every byte that is not an RFC 5987 attr-char.
func encodeExtValue(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if isAttrChar(c) {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&0x0f])
	}
	return b.String()
}

func isAttrChar(c byte) bool {
	switch {
	case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		return true
	}
	return strings.IndexByte("!#$&+-.^_`|~", c) >= 0
}
