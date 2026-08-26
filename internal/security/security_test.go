package security_test

import (
	"strings"
	"testing"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/security"
)

func TestPasswordHashingIsSaltedAndVerifiable(t *testing.T) {
	const plain = "Assay#Bootstrap2026"

	first, err := security.HashPassword(plain)
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	second, err := security.HashPassword(plain)
	if err != nil {
		t.Fatalf("hash password again: %v", err)
	}
	if first == second {
		t.Fatal("two digests of the same password must differ because of the salt")
	}
	if strings.Contains(first, plain) {
		t.Fatal("a digest must not contain the plaintext")
	}
	if !strings.HasPrefix(first, "pbkdf2-sha256$") {
		t.Fatalf("unexpected digest format %q", first)
	}

	matches, err := security.VerifyPassword(first, plain)
	if err != nil {
		t.Fatalf("verify password: %v", err)
	}
	if !matches {
		t.Fatal("the correct password must verify")
	}

	matches, err = security.VerifyPassword(first, plain+"x")
	if err != nil {
		t.Fatalf("verify wrong password: %v", err)
	}
	if matches {
		t.Fatal("a wrong password must not verify")
	}
}

func TestShortPasswordsRejected(t *testing.T) {
	for _, candidate := range []string{"", "   ", "short"} {
		if _, err := security.HashPassword(candidate); err == nil {
			t.Fatalf("password %q must be rejected", candidate)
		} else if apperr.CodeOf(err) != apperr.CodeInvalidArgument {
			t.Fatalf("expected an invalid argument for %q, got %v", candidate, err)
		}
	}
}

func TestCorruptedDigestIsReportedAsInternal(t *testing.T) {
	cases := []string{
		"",
		"plain-text",
		"pbkdf2-sha256$notanumber$c2FsdA$ZGlnZXN0",
		"pbkdf2-sha256$0$c2FsdA$ZGlnZXN0",
		"scrypt$1000$c2FsdA$ZGlnZXN0",
		"pbkdf2-sha256$1000$not-base64!$ZGlnZXN0",
	}
	for _, stored := range cases {
		if _, err := security.VerifyPassword(stored, "whatever"); err == nil {
			t.Fatalf("digest %q must be reported as corrupted", stored)
		} else if apperr.CodeOf(err) != apperr.CodeInternal {
			t.Fatalf("digest %q must be an internal error, got %v", stored, err)
		}
	}
}

func TestSessionTokensAreUniqueAndOnlyStoredAsDigest(t *testing.T) {
	first, firstDigest, err := security.NewSessionToken()
	if err != nil {
		t.Fatalf("new token: %v", err)
	}
	second, secondDigest, err := security.NewSessionToken()
	if err != nil {
		t.Fatalf("new token: %v", err)
	}
	if first == second {
		t.Fatal("two tokens must differ")
	}
	if firstDigest == secondDigest {
		t.Fatal("two digests must differ")
	}
	if strings.Contains(firstDigest, first) {
		t.Fatal("a digest must not contain the token")
	}
	if security.DigestToken(first) != firstDigest {
		t.Fatal("digesting the token again must be stable")
	}
	if len(firstDigest) != 64 {
		t.Fatalf("expected a hex encoded sha-256 digest, got %d characters", len(firstDigest))
	}
}

func TestBearerTokenParsing(t *testing.T) {
	token, err := security.BearerToken("Bearer abc.def")
	if err != nil {
		t.Fatalf("parse bearer token: %v", err)
	}
	if token != "abc.def" {
		t.Fatalf("unexpected token %q", token)
	}
	if token, err = security.BearerToken("  bearer   spaced  "); err != nil || token != "spaced" {
		t.Fatalf("the scheme must be case insensitive and trimmed, got %q (%v)", token, err)
	}

	for _, header := range []string{"", "   ", "Token abc", "Bearer", "Bearer   ", "Basic dXNlcjpwYXNz"} {
		if _, err := security.BearerToken(header); err == nil {
			t.Fatalf("header %q must be rejected", header)
		} else if apperr.CodeOf(err) != apperr.CodeUnauthenticated {
			t.Fatalf("header %q must be unauthenticated, got %v", header, err)
		}
	}
}

func TestRequestAndReferenceCodes(t *testing.T) {
	first := security.NewRequestID()
	second := security.NewRequestID()
	if first == second {
		t.Fatal("request identifiers must be unique")
	}
	if !strings.HasPrefix(first, "req_") {
		t.Fatalf("unexpected request id %q", first)
	}

	code := security.NewReferenceCode("RT-")
	if !strings.HasPrefix(code, "RT-") {
		t.Fatalf("unexpected reference code %q", code)
	}
	if code == security.NewReferenceCode("RT-") {
		t.Fatal("reference codes must be unique")
	}
	if strings.ToUpper(code) != code {
		t.Fatalf("reference codes must be upper case, got %q", code)
	}
}
