// Package auth verifies the two kinds of token the File Service accepts on its
// public routes (plan §6.1):
//
//   - the user JWT issued by auth-company (RS256, JWT_CONTRACT.md), checked by
//     UserVerifier with the public key of the auth service;
//   - the personal download token (HS256, D10), issued and checked by
//     LinkTokens with a secret only the File Service knows.
//
// The two never mix: each verifier pins its own algorithm, issuer and
// audience, so a user JWT cannot be used as a download token, nor the other
// way round, and a token signed with the wrong kind of key is refused before
// any signature check.
//
// Every failure is an error wrapping domain.ErrInvalidToken: the caller gets
// the same 401 whatever the reason, and the reason only goes to the logs. A
// token is never part of an error or of a log line.
package auth

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
)

// Values fixed by JWT_CONTRACT.md.
const (
	UserIssuer   = "brightfield-auth"
	UserAudience = "brightfield-api"
	// UserKeyID is the only key of the auth service (no rotation in the
	// project). The kid header is compared with it and never used otherwise.
	UserKeyID = "auth-key-1"
	// PlatformCompanyID is the fictitious company of platform administrators.
	// It owns no file; access is decided by the role, never by this value.
	PlatformCompanyID = "00000000-0000-0000-0000-000000000000"
)

// MaxTokenBytes bounds a token before it is parsed. Real tokens are a few
// hundred bytes; the request headers are limited to 16 KiB anyway.
const MaxTokenBytes = 4096

// minRSABits refuses a key too weak to be the auth service's (it uses 3072).
const minRSABits = 2048

// Role is the role claim of a user JWT.
type Role string

// Roles of JWT_CONTRACT.md. Any other value makes the token invalid.
const (
	RoleMarketingUser Role = "marketing_user"
	RolePlatformAdmin Role = "platform_admin"
)

// Principal is the authenticated user of a request.
type Principal struct {
	UserID    string
	CompanyID string
	Role      Role
}

// userClaims is the payload of a user JWT (camelCase, no sub).
type userClaims struct {
	UserID    string `json:"userId"`
	CompanyID string `json:"companyId"`
	Role      string `json:"role"`
	jwt.RegisteredClaims
}

// UserVerifier checks user JWTs. It is safe for concurrent use.
type UserVerifier struct {
	key    *rsa.PublicKey
	parser *jwt.Parser
}

// NewUserVerifier returns a verifier for tokens signed by the private key
// matching key. now is the clock (nil means time.Now).
func NewUserVerifier(key *rsa.PublicKey, now func() time.Time) (*UserVerifier, error) {
	if key == nil {
		return nil, errors.New("auth: a public key is required")
	}
	if key.N.BitLen() < minRSABits {
		return nil, fmt.Errorf("auth: the public key has %d bits, at least %d are required", key.N.BitLen(), minRSABits)
	}
	if now == nil {
		now = time.Now
	}
	return &UserVerifier{
		key: key,
		parser: jwt.NewParser(
			jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}), // never none, never HS256
			jwt.WithIssuer(UserIssuer),
			jwt.WithAudience(UserAudience),
			jwt.WithExpirationRequired(),
			jwt.WithIssuedAt(),
			jwt.WithTimeFunc(now),
		),
	}, nil
}

// Verify checks token and returns its principal (JWT_CONTRACT.md §6).
//
// It does not decide what the principal may do: a valid platform_admin token
// is returned as such, and the route refuses it with 403.
func (v *UserVerifier) Verify(token string) (Principal, error) {
	if token == "" {
		return Principal{}, invalid("no token")
	}
	if len(token) > MaxTokenBytes {
		return Principal{}, invalid("token too long")
	}

	var claims userClaims
	_, err := v.parser.ParseWithClaims(token, &claims, func(t *jwt.Token) (any, error) {
		// The key only comes from the configured file: jku, x5u and jwk are
		// ignored, and kid is only compared with the known value.
		if kid, _ := t.Header["kid"].(string); kid != UserKeyID {
			return nil, errors.New("unknown key id")
		}
		return v.key, nil
	})
	if err != nil {
		return Principal{}, invalid(reason(err))
	}

	role := Role(claims.Role)
	switch {
	case claims.IssuedAt == nil:
		return Principal{}, invalid("iat is missing")
	case !domain.ValidID(claims.UserID):
		return Principal{}, invalid("userId is missing or malformed")
	case !domain.ValidID(claims.CompanyID):
		return Principal{}, invalid("companyId is missing or malformed")
	case role != RoleMarketingUser && role != RolePlatformAdmin:
		return Principal{}, invalid("unknown role")
	case role != RolePlatformAdmin && claims.CompanyID == PlatformCompanyID:
		return Principal{}, invalid("platform company with a non-admin role")
	}
	return Principal{UserID: claims.UserID, CompanyID: claims.CompanyID, Role: role}, nil
}

// LoadPublicKey reads the RSA public key of the auth service from a PEM file
// (FS_JWT_PUBLIC_KEY_PATH): a "PUBLIC KEY" (PKIX) or "RSA PUBLIC KEY" (PKCS #1)
// block.
func LoadPublicKey(path string) (*rsa.PublicKey, error) {
	data, err := os.ReadFile(path) //nolint:gosec // the path comes from the service configuration
	if err != nil {
		return nil, fmt.Errorf("auth: read public key: %w", err)
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("auth: %s holds no PEM block", path)
	}
	switch block.Type {
	case "PUBLIC KEY":
		parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("auth: parse public key: %w", err)
		}
		key, ok := parsed.(*rsa.PublicKey)
		if !ok {
			return nil, fmt.Errorf("auth: %s holds a %T, an RSA public key is required", path, parsed)
		}
		return key, nil
	case "RSA PUBLIC KEY":
		key, err := x509.ParsePKCS1PublicKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("auth: parse public key: %w", err)
		}
		return key, nil
	default:
		// Never echo the content: a private key put here by mistake stays out of the logs.
		return nil, fmt.Errorf("auth: %s holds a %q block, a public key is required", path, block.Type)
	}
}

// invalid returns the error of a refused token: domain.ErrInvalidToken for the
// caller, the reason for the logs.
func invalid(why string) error {
	return fmt.Errorf("%w: %s", domain.ErrInvalidToken, why)
}

// reason turns a parser error into a short, fixed text. The error of the
// library is not passed on: it can quote parts of the token.
func reason(err error) string {
	switch {
	case errors.Is(err, jwt.ErrTokenExpired):
		return "token expired"
	case errors.Is(err, jwt.ErrTokenUsedBeforeIssued), errors.Is(err, jwt.ErrTokenNotValidYet):
		return "token not valid yet"
	case errors.Is(err, jwt.ErrTokenInvalidAudience):
		return "wrong audience"
	case errors.Is(err, jwt.ErrTokenInvalidIssuer):
		return "wrong issuer"
	case errors.Is(err, jwt.ErrTokenRequiredClaimMissing):
		return "required claim missing"
	case errors.Is(err, jwt.ErrTokenSignatureInvalid):
		return "bad signature or algorithm"
	case errors.Is(err, jwt.ErrTokenUnverifiable):
		return "unverifiable token (key id)"
	case errors.Is(err, jwt.ErrTokenMalformed):
		return "malformed token"
	default:
		return "invalid token"
	}
}
