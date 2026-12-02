package domain

import (
	"crypto/rand"
	"encoding/base32"
	"regexp"
	"strings"
)

// FileIDPrefix starts every file identifier.
const FileIDPrefix = "file_"

// fileIDRandomBytes gives 128 bits of entropy: identifiers cannot be guessed (D8).
const fileIDRandomBytes = 16

var (
	idEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

	// External identifiers (companyId, campaignId, taskId, userId): UUIDs or
	// prefixed IDs such as "cmp_123". The pattern keeps them safe in object keys,
	// SQL, logs and headers.
	idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

	// file_ + 26 base32 characters (lower case).
	fileIDPattern = regexp.MustCompile(`^file_[a-z2-7]{26}$`)
)

// NewFileID returns a new random file identifier, e.g. "file_mfrggzdfmztwq2lknnwg23tpoa".
func NewFileID() string {
	b := make([]byte, fileIDRandomBytes)
	// crypto/rand.Read never returns an error since Go 1.24: it crashes the
	// program instead, which is what we want if the system has no randomness.
	_, _ = rand.Read(b)
	return FileIDPrefix + strings.ToLower(idEncoding.EncodeToString(b))
}

// ValidFileID reports whether s has the shape of an identifier made by NewFileID.
func ValidFileID(s string) bool { return fileIDPattern.MatchString(s) }

// ValidID reports whether s is a safe external identifier (companyId, campaignId,
// taskId, userId).
func ValidID(s string) bool { return idPattern.MatchString(s) }
