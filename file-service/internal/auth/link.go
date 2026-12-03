package auth

import (
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
)

// Values of the download tokens (D10). They differ from those of the user
// JWT on purpose.
const (
	LinkIssuer   = "file-service"
	LinkAudience = "brightfield-file-download"
)

// MinLinkSecretBytes is the minimum length of the HS256 secret.
const MinLinkSecretBytes = 32

// Link is what a download token is bound to: one file, of one company, for
// one user. The user is only recorded (who downloaded what); the file and the
// company are checked again when the token is used.
type Link struct {
	FileID    string
	CompanyID string
	UserID    string
}

// linkClaims is the payload of a download token. Short names: the token
// travels in a URL.
type linkClaims struct {
	FileID    string `json:"fid"`
	CompanyID string `json:"cid"`
	UserID    string `json:"uid"`
	jwt.RegisteredClaims
}

// LinkTokens issues and verifies personal download tokens. They are stateless
// signed tokens, so the two replicas need no shared state; the accepted
// consequence is that a token stays valid until it expires (plan §6.2).
// It is safe for concurrent use.
type LinkTokens struct {
	secret []byte
	ttl    time.Duration
	now    func() time.Time
	parser *jwt.Parser
}

// NewLinkTokens returns the issuer and verifier of download tokens valid for
// ttl. now is the clock (nil means time.Now).
func NewLinkTokens(secret []byte, ttl time.Duration, now func() time.Time) (*LinkTokens, error) {
	if len(secret) < MinLinkSecretBytes {
		return nil, fmt.Errorf("auth: the download token secret must be at least %d bytes", MinLinkSecretBytes)
	}
	if ttl <= 0 {
		return nil, errors.New("auth: the download link TTL must be positive")
	}
	if now == nil {
		now = time.Now
	}
	return &LinkTokens{
		secret: append([]byte(nil), secret...),
		ttl:    ttl,
		now:    now,
		parser: jwt.NewParser(
			jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
			jwt.WithIssuer(LinkIssuer),
			jwt.WithAudience(LinkAudience),
			jwt.WithExpirationRequired(),
			jwt.WithIssuedAt(),
			jwt.WithTimeFunc(now),
		),
	}, nil
}

// Issue returns a token for l and the time it expires. The identifiers must
// be valid: the caller has checked that the file exists and belongs to the
// company.
func (t *LinkTokens) Issue(l Link) (token string, expiresAt time.Time, err error) {
	if !domain.ValidFileID(l.FileID) || !domain.ValidID(l.CompanyID) || !domain.ValidID(l.UserID) {
		return "", time.Time{}, errors.New("auth: a download link needs a valid file, company and user")
	}
	issuedAt := t.now().UTC().Truncate(time.Second) // JWT times are in seconds
	expiresAt = issuedAt.Add(t.ttl)
	token, err = jwt.NewWithClaims(jwt.SigningMethodHS256, linkClaims{
		FileID:    l.FileID,
		CompanyID: l.CompanyID,
		UserID:    l.UserID,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    LinkIssuer,
			Audience:  jwt.ClaimStrings{LinkAudience},
			IssuedAt:  jwt.NewNumericDate(issuedAt),
			ExpiresAt: jwt.NewNumericDate(expiresAt),
		},
	}).SignedString(t.secret)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("auth: sign download token: %w", err)
	}
	return token, expiresAt, nil
}

// Verify checks token and that it was issued for fileID, and returns what it
// is bound to. A token of another file is refused like any other bad token.
func (t *LinkTokens) Verify(token, fileID string) (Link, error) {
	if token == "" {
		return Link{}, invalid("no download token")
	}
	if len(token) > MaxTokenBytes {
		return Link{}, invalid("download token too long")
	}

	var claims linkClaims
	_, err := t.parser.ParseWithClaims(token, &claims, func(*jwt.Token) (any, error) {
		return t.secret, nil
	})
	if err != nil {
		return Link{}, invalid("download token: " + reason(err))
	}
	switch {
	case claims.IssuedAt == nil:
		return Link{}, invalid("download token: iat is missing")
	case !domain.ValidFileID(claims.FileID) || !domain.ValidID(claims.CompanyID) || !domain.ValidID(claims.UserID):
		return Link{}, invalid("download token: malformed identifiers")
	case claims.FileID != fileID:
		return Link{}, invalid("download token of another file")
	}
	return Link{FileID: claims.FileID, CompanyID: claims.CompanyID, UserID: claims.UserID}, nil
}
