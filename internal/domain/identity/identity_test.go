package identity_test

import (
	"testing"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/clock"
	"github.com/vance1852/foodlab-assay-control/internal/domain/identity"
)

var reference = time.Date(2026, 8, 25, 9, 0, 0, 0, clock.Zone())

func TestRoleCapabilitiesAreSeparated(t *testing.T) {
	cases := []struct {
		role       identity.Role
		capability identity.Capability
		allowed    bool
	}{
		{identity.RoleIntakeOfficer, identity.CapabilityCreateRequest, true},
		{identity.RoleIntakeOfficer, identity.CapabilityRegisterSample, true},
		{identity.RoleIntakeOfficer, identity.CapabilityScheduleAssay, false},
		{identity.RoleIntakeOfficer, identity.CapabilityIssueReport, false},
		{identity.RoleLabAnalyst, identity.CapabilityScheduleAssay, true},
		{identity.RoleLabAnalyst, identity.CapabilityRecordResult, true},
		{identity.RoleLabAnalyst, identity.CapabilityReviewResult, false},
		{identity.RoleLabAnalyst, identity.CapabilityCreateRequest, false},
		{identity.RoleQualityReviewer, identity.CapabilityReviewResult, true},
		{identity.RoleQualityReviewer, identity.CapabilityIssueReport, true},
		{identity.RoleQualityReviewer, identity.CapabilityCloseRequest, true},
		{identity.RoleQualityReviewer, identity.CapabilityRecordResult, false},
	}
	for _, testCase := range cases {
		if got := testCase.role.Can(testCase.capability); got != testCase.allowed {
			t.Fatalf("role %s and capability %s: expected %v", testCase.role, testCase.capability, testCase.allowed)
		}
	}

	// Every workflow role can read a request, otherwise the chain would break.
	for _, role := range []identity.Role{identity.RoleIntakeOfficer, identity.RoleLabAnalyst, identity.RoleQualityReviewer} {
		if !role.Can(identity.CapabilityViewRequest) {
			t.Fatalf("role %s must be able to read requests", role)
		}
	}
}

func TestRoleParsingAndCapabilityListing(t *testing.T) {
	role, err := identity.ParseRole("  Lab_Analyst  ")
	if err != nil {
		t.Fatalf("role parsing must trim and fold case: %v", err)
	}
	if role != identity.RoleLabAnalyst {
		t.Fatalf("unexpected role %q", role)
	}
	if _, err := identity.ParseRole("director"); err == nil {
		t.Fatal("an unknown role must be rejected")
	}
	if identity.Role("director").Valid() {
		t.Fatal("an unknown role is not valid")
	}

	capabilities := identity.RoleQualityReviewer.Capabilities()
	if len(capabilities) == 0 {
		t.Fatal("a known role must expose capabilities")
	}
	for i := 1; i < len(capabilities); i++ {
		if capabilities[i-1] > capabilities[i] {
			t.Fatal("capabilities must be reported in a stable order")
		}
	}
	if len(identity.Role("director").Capabilities()) != 0 {
		t.Fatal("an unknown role has no capabilities")
	}
}

func TestUserAuthorizeReportsTheRightCode(t *testing.T) {
	user := identity.User{
		ID:           2,
		LaboratoryID: 1,
		Username:     "lab.analyst",
		DisplayName:  "Lin Zhaohui",
		Role:         identity.RoleLabAnalyst,
		PasswordHash: "pbkdf2-sha256$1$salt$digest",
		Active:       true,
		CreatedAt:    reference,
		UpdatedAt:    reference,
	}
	if err := user.Validate(); err != nil {
		t.Fatalf("a complete account must validate: %v", err)
	}
	if err := user.Authorize(identity.CapabilityRecordResult); err != nil {
		t.Fatalf("an analyst must be allowed to record results: %v", err)
	}
	if code := apperr.CodeOf(user.Authorize(identity.CapabilityIssueReport)); code != apperr.CodePermissionDenied {
		t.Fatalf("a missing capability must be a permission denial, got %q", code)
	}

	disabled := user
	disabled.Active = false
	if code := apperr.CodeOf(disabled.Authorize(identity.CapabilityRecordResult)); code != apperr.CodeUnauthenticated {
		t.Fatalf("a disabled account must be unauthenticated, got %q", code)
	}

	invalid := map[string]func(*identity.User){
		"missing laboratory":  func(u *identity.User) { u.LaboratoryID = 0 },
		"missing username":    func(u *identity.User) { u.Username = " " },
		"missing displayname": func(u *identity.User) { u.DisplayName = "" },
		"unknown role":        func(u *identity.User) { u.Role = identity.Role("director") },
		"missing digest":      func(u *identity.User) { u.PasswordHash = "" },
	}
	for name, mutate := range invalid {
		candidate := user
		mutate(&candidate)
		if err := candidate.Validate(); err == nil {
			t.Fatalf("%s must be rejected", name)
		}
	}
}

func newSession() identity.Session {
	return identity.Session{
		ID:           5,
		UserID:       2,
		LaboratoryID: 1,
		TokenDigest:  "a1b2c3",
		Generation:   3,
		IssuedAt:     reference,
		ExpiresAt:    reference.Add(2 * time.Hour),
		LastSeenAt:   reference,
	}
}

func TestSessionExpiryBoundaryIsInclusive(t *testing.T) {
	session := newSession()
	if session.Expired(session.ExpiresAt.Add(-time.Second)) {
		t.Fatal("a session is usable one second before it expires")
	}
	if !session.Expired(session.ExpiresAt) {
		t.Fatal("a session is expired at its expiry instant")
	}
	if err := session.EnsureUsable(session.ExpiresAt, 3); err == nil {
		t.Fatal("an expired session must be rejected")
	} else if apperr.CodeOf(err) != apperr.CodeUnauthenticated {
		t.Fatalf("expected an authentication failure, got %v", err)
	}
	if err := session.EnsureUsable(reference.Add(time.Hour), 3); err != nil {
		t.Fatalf("a live session must be usable: %v", err)
	}
}

func TestSessionGenerationFencing(t *testing.T) {
	session := newSession()
	if err := session.EnsureUsable(reference.Add(time.Minute), 4); err == nil {
		t.Fatal("a superseded session must be rejected")
	}
	if err := session.EnsureUsable(reference.Add(time.Minute), 3); err != nil {
		t.Fatalf("the current generation must stay usable: %v", err)
	}
}

func TestRevokedSessionIsRejectedFirst(t *testing.T) {
	session := newSession()
	revokedAt := reference.Add(time.Minute)
	session.RevokedAt = &revokedAt
	if !session.Revoked() {
		t.Fatal("a session with a revocation timestamp is revoked")
	}
	err := session.EnsureUsable(reference.Add(2*time.Minute), 3)
	if err == nil {
		t.Fatal("a revoked session must be rejected")
	}
	if apperr.MessageOf(err) != "session has been revoked" {
		t.Fatalf("expected the revocation message, got %q", apperr.MessageOf(err))
	}
}

func TestSessionValidation(t *testing.T) {
	if err := newSession().Validate(); err != nil {
		t.Fatalf("a complete session must validate: %v", err)
	}
	invalid := map[string]func(*identity.Session){
		"missing user":   func(s *identity.Session) { s.UserID = 0 },
		"missing digest": func(s *identity.Session) { s.TokenDigest = "" },
		"missing expiry": func(s *identity.Session) { s.ExpiresAt = time.Time{} },
		"expiry before issue": func(s *identity.Session) {
			s.ExpiresAt = s.IssuedAt.Add(-time.Minute)
		},
		"zero generation": func(s *identity.Session) { s.Generation = 0 },
	}
	for name, mutate := range invalid {
		candidate := newSession()
		mutate(&candidate)
		if err := candidate.Validate(); err == nil {
			t.Fatalf("%s must be rejected", name)
		}
	}
}

func TestPrincipalDelegatesAuthorisation(t *testing.T) {
	principal := identity.Principal{
		User: identity.User{
			ID:           9,
			LaboratoryID: 11,
			Username:     "quality.reviewer",
			DisplayName:  "Zhao Mengqi",
			Role:         identity.RoleQualityReviewer,
			PasswordHash: "pbkdf2-sha256$1$salt$digest",
			Active:       true,
		},
		Session: newSession(),
	}
	if principal.LaboratoryID() != 11 {
		t.Fatalf("unexpected tenant scope %d", principal.LaboratoryID())
	}
	if err := principal.Authorize(identity.CapabilityIssueReport); err != nil {
		t.Fatalf("a reviewer must be allowed to issue reports: %v", err)
	}
	if err := principal.Authorize(identity.CapabilityRegisterSample); err == nil {
		t.Fatal("a reviewer must not register samples")
	}
}

func TestLaboratoryValidation(t *testing.T) {
	lab := identity.Laboratory{Code: "SHFA01", Name: "Shanghai Food Assay Center", Active: true}
	if err := lab.Validate(); err != nil {
		t.Fatalf("a complete laboratory must validate: %v", err)
	}
	lab.Code = ""
	if err := lab.Validate(); err == nil {
		t.Fatal("a laboratory without a code must be rejected")
	}
	lab = identity.Laboratory{Code: "SHFA01"}
	if err := lab.Validate(); err == nil {
		t.Fatal("a laboratory without a name must be rejected")
	}
}
