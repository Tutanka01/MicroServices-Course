package domain

import (
	"bytes"
	"mime"
	"unicode/utf8"
)

// SniffLen is the number of leading bytes CheckContent needs (like net/http).
const SniffLen = 512

// Aliases sent by some clients, mapped to the canonical type.
var typeAliases = map[string]string{
	"text/x-markdown":              TypeMarkdown,
	"image/jpg":                    TypeJPEG,
	"image/pjpeg":                  TypeJPEG,
	"application/x-zip-compressed": TypeZIP,
}

// NormalizeContentType returns the media type of a Content-Type header in lower
// case, without parameters (charset...), with aliases resolved.
func NormalizeContentType(header string) (string, error) {
	if header == "" {
		return "", Invalid("Content-Type is required.")
	}
	mediaType, _, err := mime.ParseMediaType(header)
	if err != nil {
		return "", Invalid("Content-Type is malformed.")
	}
	if canonical, ok := typeAliases[mediaType]; ok {
		return canonical, nil
	}
	return mediaType, nil
}

var (
	sigPDF  = []byte("%PDF-")
	sigZIP  = []byte("PK\x03\x04") // also DOCX and PPTX, which are ZIP archives
	sigPNG  = []byte("\x89PNG\r\n\x1a\n")
	sigJPEG = []byte("\xff\xd8\xff")
	sigRIFF = []byte("RIFF")
	sigWEBP = []byte("WEBP")
	sigFTYP = []byte("ftyp")
)

// CheckContent reports whether prefix, the first bytes of a file (up to
// SniffLen), matches the normalised content type. It is a defence in depth: it
// stops a renamed executable or a mislabelled file, not a crafted one.
//
// An empty prefix is an empty file, which no kind accepts.
func CheckContent(contentType string, prefix []byte) error {
	if len(prefix) == 0 {
		return Invalid("The file is empty.")
	}
	var ok bool
	switch contentType {
	case TypePDF:
		ok = bytes.HasPrefix(prefix, sigPDF)
	case TypeDOCX, TypePPTX, TypeZIP:
		// shortcut: DOCX and PPTX only check the ZIP signature, like the
		// campaign-manager; opening the archive is not worth it here.
		ok = bytes.HasPrefix(prefix, sigZIP)
	case TypePNG:
		ok = bytes.HasPrefix(prefix, sigPNG)
	case TypeJPEG:
		ok = bytes.HasPrefix(prefix, sigJPEG)
	case TypeWebP:
		ok = len(prefix) >= 12 && bytes.Equal(prefix[0:4], sigRIFF) && bytes.Equal(prefix[8:12], sigWEBP)
	case TypeMP4:
		ok = len(prefix) >= 8 && bytes.Equal(prefix[4:8], sigFTYP)
	case TypeText, TypeMarkdown:
		ok = isUTF8Text(prefix)
	default:
		return ErrUnsupportedType
	}
	if !ok {
		return ErrContentMismatch
	}
	return nil
}

// isUTF8Text reports whether the prefix looks like UTF-8 text: no NUL byte and
// valid UTF-8. A multi-byte character cut at the end of the prefix is accepted.
func isUTF8Text(prefix []byte) bool {
	if bytes.IndexByte(prefix, 0) >= 0 {
		return false
	}
	// Drop an incomplete last character (at most 3 bytes of a 4-byte rune).
	for i := 1; i <= utf8.UTFMax-1 && i <= len(prefix); i++ {
		if utf8.RuneStart(prefix[len(prefix)-i]) {
			if !utf8.FullRune(prefix[len(prefix)-i:]) {
				prefix = prefix[:len(prefix)-i]
			}
			break
		}
	}
	return utf8.Valid(prefix)
}
