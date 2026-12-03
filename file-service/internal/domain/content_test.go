package domain

import (
	"errors"
	"testing"
)

func TestNormalizeContentType(t *testing.T) {
	tests := []struct {
		header  string
		want    string
		wantErr bool
	}{
		{"application/pdf", TypePDF, false},
		{"Application/PDF", TypePDF, false},
		{"text/markdown; charset=utf-8", TypeMarkdown, false},
		{"text/x-markdown", TypeMarkdown, false},
		{"image/jpg", TypeJPEG, false},
		{"application/x-zip-compressed", TypeZIP, false},
		{"application/octet-stream", "application/octet-stream", false},
		{"", "", true},
		{"not a type;;", "", true},
	}
	for _, tt := range tests {
		got, err := NormalizeContentType(tt.header)
		if tt.wantErr {
			if !errors.Is(err, ErrInvalid) {
				t.Errorf("NormalizeContentType(%q) error = %v, want a validation error", tt.header, err)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("NormalizeContentType(%q) = %q, %v; want %q, nil", tt.header, got, err, tt.want)
		}
	}
}

func TestCheckContent(t *testing.T) {
	mp4 := []byte("\x00\x00\x00\x20ftypisom\x00\x00\x02\x00")
	webp := []byte("RIFF\x24\x00\x00\x00WEBPVP8 ")

	tests := []struct {
		name        string
		contentType string
		prefix      []byte
		want        error
	}{
		{"pdf", TypePDF, []byte("%PDF-1.7\n"), nil},
		{"pdf renamed exe", TypePDF, []byte("MZ\x90\x00"), ErrContentMismatch},
		{"docx", TypeDOCX, []byte("PK\x03\x04\x14\x00"), nil},
		{"pptx", TypePPTX, []byte("PK\x03\x04\x14\x00"), nil},
		{"docx that is a pdf", TypeDOCX, []byte("%PDF-1.4"), ErrContentMismatch},
		{"zip", TypeZIP, []byte("PK\x03\x04"), nil},
		{"png", TypePNG, []byte("\x89PNG\r\n\x1a\n\x00\x00"), nil},
		{"png that is a jpeg", TypePNG, []byte("\xff\xd8\xff\xe0"), ErrContentMismatch},
		{"jpeg", TypeJPEG, []byte("\xff\xd8\xff\xe0\x00\x10JFIF"), nil},
		{"webp", TypeWebP, webp, nil},
		{"webp too short", TypeWebP, []byte("RIFF"), ErrContentMismatch},
		{"mp4", TypeMP4, mp4, nil},
		{"mp4 too short", TypeMP4, []byte("\x00\x00"), ErrContentMismatch},
		{"text", TypeText, []byte("Product launch brief\n"), nil},
		{"markdown with accents", TypeMarkdown, []byte("# Lancement produit — été\n"), nil},
		{"markdown with NUL byte", TypeMarkdown, []byte("# Title\x00"), ErrContentMismatch},
		{"text with invalid utf-8", TypeText, []byte("abc\xff\xfedef"), ErrContentMismatch},
		{"text cut inside a character", TypeText, []byte("caf\xc3"), nil},
		{"text cut inside a 4-byte character", TypeText, []byte("ok \xf0\x9f\x98"), nil},
		{"empty file", TypePDF, nil, ErrInvalid},
		{"unknown type", "application/x-msdownload", []byte("MZ"), ErrUnsupportedType},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckContent(tt.contentType, tt.prefix)
			if tt.want == nil {
				if err != nil {
					t.Fatalf("CheckContent() = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, tt.want) {
				t.Fatalf("CheckContent() = %v, want %v", err, tt.want)
			}
		})
	}
}

// Every allowed content type of every kind must be checkable, otherwise an
// upload of that type would always be refused.
func TestEveryAllowedTypeIsCheckable(t *testing.T) {
	for _, k := range Kinds {
		for _, ct := range RuleOf(k).AllowedTypes {
			if err := CheckContent(ct, []byte("x")); errors.Is(err, ErrUnsupportedType) && !errors.Is(err, ErrContentMismatch) {
				t.Errorf("kind %q allows %q but CheckContent does not know it", k, ct)
			}
		}
	}
}
