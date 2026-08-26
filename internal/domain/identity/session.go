package identity

import (
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
)

// Session is a revocable server side session. Only the token digest is stored,
// and the generation counter fences tokens that were issued before a logout.
type Session struct {
	ID           int64
	UserID       int64
	LaboratoryID int64
	TokenDigest  string
	Generation   int64
	IssuedAt     time.Time
	ExpiresAt    time.Time
	LastSeenAt   time.Time
	RevokedAt    *time.Time
}

// Validate rejects sessions that cannot be persisted.
func (s Session) Validate() error {
	if s.UserID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "session must reference a user")
	}
	if s.TokenDigest == "" {
		return apperr.New(apperr.CodeInvalidArgument, "session must carry a token digest")
	}
	if s.ExpiresAt.IsZero() || !s.ExpiresAt.After(s.IssuedAt) {
		return apperr.New(apperr.CodeInvalidArgument, "session expiry must be after issuance")
	}
	if s.Generation <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "session generation must be positive")
	}
	return nil
}

// Revoked reports whether the session was explicitly revoked.
func (s Session) Revoked() bool {
	return s.RevokedAt != nil
}

// Expired reports whether the session has passed its expiry instant. The
// boundary is inclusive: a session is no longer usable at the exact expiry.
func (s Session) Expired(now time.Time) bool {
	return !now.Before(s.ExpiresAt)
}

// EnsureUsable is the single gate used by the authentication middleware.
func (s Session) EnsureUsable(now time.Time, currentGeneration int64) error {
	if s.Revoked() {
		return apperr.New(apperr.CodeUnauthenticated, "session has been revoked")
	}
	if s.Expired(now) {
		return apperr.New(apperr.CodeUnauthenticated, "session has expired")
	}
	if s.Generation < currentGeneration {
		return apperr.New(apperr.CodeUnauthenticated, "session was superseded by a newer sign-in state")
	}
	return nil
}

// Principal is the authenticated caller carried through the request context.
type Principal struct {
	User    User
	Session Session
}

// Authorize forwards the capability check to the account.
func (p Principal) Authorize(capability Capability) error {
	return p.User.Authorize(capability)
}

// LaboratoryID returns the tenant scope of the caller.
func (p Principal) LaboratoryID() int64 {
	return p.User.LaboratoryID
}

// Laboratory is a testing site. Every business row is scoped to one laboratory
// so tenant isolation can be enforced in SQL.
type Laboratory struct {
	ID           int64
	Code         string
	Name         string
	AccreditedTo string
	Active       bool
	CreatedAt    time.Time
}

// Validate rejects laboratories that cannot be persisted.
func (l Laboratory) Validate() error {
	if l.Code == "" {
		return apperr.New(apperr.CodeInvalidArgument, "laboratory code must not be empty")
	}
	if l.Name == "" {
		return apperr.New(apperr.CodeInvalidArgument, "laboratory name must not be empty")
	}
	return nil
}
