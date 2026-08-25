// Package authsvc implements the identity flow: sign-in, session validation and
// revocation. Sessions live server side, so a logout invalidates the bearer token
// immediately instead of waiting for it to expire.
package authsvc

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/auditlog"
	"github.com/vance1852/foodlab-assay-control/internal/clock"
	"github.com/vance1852/foodlab-assay-control/internal/domain/audit"
	"github.com/vance1852/foodlab-assay-control/internal/domain/identity"
	"github.com/vance1852/foodlab-assay-control/internal/repository"
	"github.com/vance1852/foodlab-assay-control/internal/reqctx"
	"github.com/vance1852/foodlab-assay-control/internal/security"
)

// Service owns the identity use cases.
type Service struct {
	store      repository.Store
	clock      clock.Clock
	sessionTTL time.Duration
}

// New builds the identity service.
func New(store repository.Store, clk clock.Clock, sessionTTL time.Duration) *Service {
	if sessionTTL <= 0 {
		sessionTTL = 12 * time.Hour
	}
	return &Service{store: store, clock: clk, sessionTTL: sessionTTL}
}

// LoginInput is the sign-in request.
type LoginInput struct {
	LaboratoryCode string
	Username       string
	Password       string
}

// LoginOutput carries the opaque bearer token and its expiry.
type LoginOutput struct {
	Token     string
	ExpiresAt time.Time
	User      identity.User
}

// Login verifies the credentials and issues a revocable session. Unknown accounts
// and wrong passwords produce the same error so the endpoint cannot be used to
// enumerate laboratory staff.
func (s *Service) Login(ctx context.Context, in LoginInput) (LoginOutput, error) {
	laboratoryCode := strings.TrimSpace(in.LaboratoryCode)
	username := strings.TrimSpace(in.Username)
	if laboratoryCode == "" || username == "" || in.Password == "" {
		return LoginOutput{}, apperr.New(apperr.CodeInvalidArgument,
			"laboratory code, username and password are required")
	}

	user, err := s.store.Identity().UserByUsername(ctx, laboratoryCode, username)
	if err != nil {
		if errors.Is(err, apperr.ErrNotFound) {
			return LoginOutput{}, apperr.New(apperr.CodeUnauthenticated, "credentials are not valid")
		}
		return LoginOutput{}, err
	}
	if !user.Active {
		return LoginOutput{}, apperr.New(apperr.CodeUnauthenticated, "account is disabled")
	}
	matches, err := security.VerifyPassword(user.PasswordHash, in.Password)
	if err != nil {
		return LoginOutput{}, err
	}
	if !matches {
		return LoginOutput{}, apperr.New(apperr.CodeUnauthenticated, "credentials are not valid")
	}

	token, digest, err := security.NewSessionToken()
	if err != nil {
		return LoginOutput{}, err
	}
	now := s.clock.Now()
	generation, err := s.store.Identity().SessionGeneration(ctx, user.ID)
	if err != nil {
		return LoginOutput{}, err
	}

	session := identity.Session{
		UserID:       user.ID,
		LaboratoryID: user.LaboratoryID,
		TokenDigest:  digest,
		Generation:   generation,
		IssuedAt:     now,
		ExpiresAt:    now.Add(s.sessionTTL),
		LastSeenAt:   now,
	}

	err = s.store.RunInTx(ctx, func(ctx context.Context, tx repository.Tx) error {
		created, err := tx.Identity().CreateSession(ctx, session)
		if err != nil {
			return err
		}
		session = created
		recorder := auditlog.For(identity.Principal{User: user, Session: created}, now)
		return recorder.Success(ctx, tx.Audit(), audit.ActionLogin, "user", user.ID, map[string]string{
			"username": user.Username,
			"role":     string(user.Role),
		})
	})
	if err != nil {
		return LoginOutput{}, err
	}

	return LoginOutput{Token: token, ExpiresAt: session.ExpiresAt, User: user}, nil
}

// Authenticate resolves a bearer token into a principal. Expired, revoked and
// superseded sessions are all reported as unauthenticated, and the last seen
// timestamp is refreshed so operators can spot stale sessions.
func (s *Service) Authenticate(ctx context.Context, token string) (identity.Principal, error) {
	if strings.TrimSpace(token) == "" {
		return identity.Principal{}, apperr.New(apperr.CodeUnauthenticated, "bearer token must not be empty")
	}
	session, err := s.store.Identity().SessionByDigest(ctx, security.DigestToken(token))
	if err != nil {
		if errors.Is(err, apperr.ErrNotFound) {
			return identity.Principal{}, apperr.New(apperr.CodeUnauthenticated, "session is not valid")
		}
		return identity.Principal{}, err
	}
	user, err := s.store.Identity().UserByID(ctx, session.UserID)
	if err != nil {
		return identity.Principal{}, err
	}
	generation, err := s.store.Identity().SessionGeneration(ctx, session.UserID)
	if err != nil {
		return identity.Principal{}, err
	}
	now := s.clock.Now()
	if err := session.EnsureUsable(now, generation); err != nil {
		return identity.Principal{}, err
	}
	if !user.Active {
		return identity.Principal{}, apperr.New(apperr.CodeUnauthenticated, "account is disabled")
	}
	if err := s.store.Identity().TouchSession(ctx, session.ID, now); err != nil {
		return identity.Principal{}, err
	}
	session.LastSeenAt = now
	return identity.Principal{User: user, Session: session}, nil
}

// Logout revokes the current session and advances the account generation, which
// fences every token that was issued before the sign-out.
func (s *Service) Logout(ctx context.Context) error {
	principal, err := reqctx.Principal(ctx)
	if err != nil {
		return err
	}
	now := s.clock.Now()
	return s.store.RunInTx(ctx, func(ctx context.Context, tx repository.Tx) error {
		if err := tx.Identity().RevokeSession(ctx, principal.Session.ID, now); err != nil {
			return err
		}
		if _, err := tx.Identity().BumpSessionGeneration(ctx, principal.User.ID); err != nil {
			return err
		}
		recorder := auditlog.For(principal, now)
		return recorder.Success(ctx, tx.Audit(), audit.ActionLogout, "session", principal.Session.ID,
			map[string]string{"username": principal.User.Username})
	})
}

// AccountInput describes a provisioned account.
type AccountInput struct {
	LaboratoryID int64
	Username     string
	DisplayName  string
	Role         identity.Role
	Password     string
}

// CreateAccount provisions a laboratory account. It is used by the bootstrap
// path; the HTTP surface deliberately does not expose account management.
func (s *Service) CreateAccount(ctx context.Context, in AccountInput) (identity.User, error) {
	if !in.Role.Valid() {
		return identity.User{}, apperr.Newf(apperr.CodeInvalidArgument,
			"role %q is not recognised", string(in.Role))
	}
	hash, err := security.HashPassword(in.Password)
	if err != nil {
		return identity.User{}, err
	}
	now := s.clock.Now()
	user := identity.User{
		LaboratoryID: in.LaboratoryID,
		Username:     strings.TrimSpace(in.Username),
		DisplayName:  strings.TrimSpace(in.DisplayName),
		Role:         in.Role,
		PasswordHash: hash,
		Active:       true,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	return s.store.Identity().CreateUser(ctx, user)
}

// SessionInfo describes the current session for the caller.
type SessionInfo struct {
	Username     string
	DisplayName  string
	Role         identity.Role
	Capabilities []identity.Capability
	ExpiresAt    time.Time
}

// Describe returns the session summary of the authenticated caller.
func (s *Service) Describe(ctx context.Context) (SessionInfo, error) {
	principal, err := reqctx.Principal(ctx)
	if err != nil {
		return SessionInfo{}, err
	}
	// The summary renders the workspace entry points of the caller, so the
	// capability index is normalised before it is handed to the transport layer.
	capabilities := identity.NormalizeSummaryCapabilities(principal.User.Role)
	if len(capabilities) == 0 {
		capabilities = principal.User.Role.Capabilities()
	}
	return SessionInfo{
		Username:     principal.User.Username,
		DisplayName:  principal.User.DisplayName,
		Role:         principal.User.Role,
		Capabilities: capabilities,
		ExpiresAt:    principal.Session.ExpiresAt,
	}, nil
}
