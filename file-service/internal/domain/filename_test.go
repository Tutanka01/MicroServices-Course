package domain

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSanitizeFilename(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"brief.pdf", "brief.pdf"},
		{"Lancement été 2026.pptx", "Lancement été 2026.pptx"},
		{"../../etc/passwd", "passwd"},
		{`C:\Users\me\brief.docx`, "brief.docx"},
		{"report\x00.pdf", "report_.pdf"},
		{"line\nbreak.md", "line_break.md"},
		{`say "hi".txt`, "say _hi_.txt"},
		{"  spaced.md  ", "spaced.md"},
		{"...", ""},
		{"", ""},
		{"dir/", ""},
		{"bad\xffutf8.txt", "bad_utf8.txt"},
	}
	for _, tt := range tests {
		if got := SanitizeFilename(tt.in); got != tt.want {
			t.Errorf("SanitizeFilename(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestSanitizeFilenameCutsOnCharacterBoundary(t *testing.T) {
	long := strings.Repeat("é", 200) + ".pdf" // 404 bytes

	got := SanitizeFilename(long)

	if len(got) > MaxFilenameBytes {
		t.Errorf("len = %d, want <= %d", len(got), MaxFilenameBytes)
	}
	if !utf8.ValidString(got) {
		t.Errorf("result is not valid UTF-8: %q", got)
	}
}

func TestContentDisposition(t *testing.T) {
	tests := []struct {
		filename, fallback, want string
	}{
		{"brief.pdf", "file_x", `attachment; filename="brief.pdf"; filename*=UTF-8''brief.pdf`},
		{"", "file_x", `attachment; filename="file_x"; filename*=UTF-8''file_x`},
		{"été 1.md", "file_x", `attachment; filename="_t_ 1.md"; filename*=UTF-8''%C3%A9t%C3%A9%201.md`},
		{"a;b,c'd%.zip", "file_x", `attachment; filename="a;b,c'd_.zip"; filename*=UTF-8''a%3Bb%2Cc%27d%25.zip`},
	}
	for _, tt := range tests {
		if got := ContentDisposition(tt.filename, tt.fallback); got != tt.want {
			t.Errorf("ContentDisposition(%q) =\n  %s\nwant\n  %s", tt.filename, got, tt.want)
		}
	}
}
