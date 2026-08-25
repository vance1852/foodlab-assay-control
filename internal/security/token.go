package security

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
)

const tokenBytes = 32

// NewSessionToken returns an opaque bearer token together with the digest that
// is stored server side. The plaintext token never leaves the login response.
func NewSessionToken() (token string, digest string, err error) {
	raw := make([]byte, tokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", "", apperr.Wrap(apperr.CodeInternal, "unable to read token entropy", err)
	}
	token = base64.RawURLEncoding.EncodeToString(raw)
	return token, DigestToken(token), nil
}

// DigestToken hashes a bearer token for lookup and comparison.
func DigestToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// NewRequestID returns a short correlation identifier for logs and error bodies.
func NewRequestID() string {
	raw := make([]byte, 12)
	if _, err := rand.Read(raw); err != nil {
		return "req-unavailable"
	}
	return "req_" + base64.RawURLEncoding.EncodeToString(raw)
}

// NewReferenceCode builds a business reference such as a report number suffix.
func NewReferenceCode(prefix string) string {
	raw := make([]byte, 6)
	if _, err := rand.Read(raw); err != nil {
		return prefix + "000000"
	}
	return prefix + strings.ToUpper(hex.EncodeToString(raw))
}

// BearerToken extracts the token from an Authorization header value.
func BearerToken(header string) (string, error) {
	trimmed := strings.TrimSpace(header)
	if trimmed == "" {
		return "", apperr.New(apperr.CodeUnauthenticated, "authorization header is required")
	}
	const prefix = "bearer "
	if len(trimmed) <= len(prefix) || !strings.EqualFold(trimmed[:len(prefix)], prefix) {
		return "", apperr.New(apperr.CodeUnauthenticated, "authorization header must use the Bearer scheme")
	}
	token := strings.TrimSpace(trimmed[len(prefix):])
	if token == "" {
		return "", apperr.New(apperr.CodeUnauthenticated, "bearer token must not be empty")
	}
	return token, nil
}
