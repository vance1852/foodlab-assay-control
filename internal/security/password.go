// Package security implements the credential primitives used by the identity
// flow: salted password derivation and opaque session tokens. Only digests are
// ever persisted, so a database dump cannot be replayed against the API.
package security

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
)

const (
	// passwordScheme labels the stored derivation format.
	passwordScheme = "pbkdf2-sha256"
	// defaultIterations balances login latency against offline cracking cost.
	defaultIterations = 24000
	saltLength        = 16
	keyLength         = 32
)

// HashPassword derives a salted digest for storage.
func HashPassword(plain string) (string, error) {
	if len(strings.TrimSpace(plain)) < 8 {
		return "", apperr.New(apperr.CodeInvalidArgument, "password must contain at least 8 characters")
	}
	salt := make([]byte, saltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", apperr.Wrap(apperr.CodeInternal, "unable to read salt entropy", err)
	}
	digest := deriveKey([]byte(plain), salt, defaultIterations, keyLength)
	encoded := fmt.Sprintf("%s$%d$%s$%s",
		passwordScheme,
		defaultIterations,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(digest),
	)
	return encoded, nil
}

// VerifyPassword compares a candidate password against a stored digest in
// constant time. A malformed stored digest is reported as an internal error
// rather than as an authentication failure so operators can detect corruption.
func VerifyPassword(stored, candidate string) (bool, error) {
	parts := strings.Split(stored, "$")
	if len(parts) != 4 || parts[0] != passwordScheme {
		return false, apperr.New(apperr.CodeInternal, "stored password digest is not in the expected format")
	}
	iterations, err := strconv.Atoi(parts[1])
	if err != nil || iterations <= 0 {
		return false, apperr.New(apperr.CodeInternal, "stored password digest has an invalid iteration count")
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil {
		return false, apperr.Wrap(apperr.CodeInternal, "stored password salt is not decodable", err)
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil {
		return false, apperr.Wrap(apperr.CodeInternal, "stored password digest is not decodable", err)
	}
	actual := deriveKey([]byte(candidate), salt, iterations, len(expected))
	return subtle.ConstantTimeCompare(expected, actual) == 1, nil
}

// deriveKey implements PBKDF2 over HMAC-SHA256. The standard library does not
// ship PBKDF2, and the platform deliberately avoids third party crypto
// dependencies for the credential path.
func deriveKey(password, salt []byte, iterations, length int) []byte {
	mac := hmac.New(sha256.New, password)
	hashLen := mac.Size()
	blocks := (length + hashLen - 1) / hashLen
	out := make([]byte, 0, blocks*hashLen)

	block := make([]byte, len(salt)+4)
	copy(block, salt)
	sum := make([]byte, hashLen)

	for index := 1; index <= blocks; index++ {
		binary.BigEndian.PutUint32(block[len(salt):], uint32(index))
		mac.Reset()
		mac.Write(block)
		current := mac.Sum(nil)
		copy(sum, current)
		for round := 1; round < iterations; round++ {
			mac.Reset()
			mac.Write(current)
			current = mac.Sum(current[:0])
			for i := range sum {
				sum[i] ^= current[i]
			}
		}
		out = append(out, sum...)
	}
	return out[:length]
}
