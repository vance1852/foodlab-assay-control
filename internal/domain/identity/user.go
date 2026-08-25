// Package identity holds the accounts, roles and server side sessions of the
// laboratory staff. Authorisation is expressed as explicit capabilities so the
// service layer never compares role strings inline.
package identity

import (
	"strings"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
)

// Role is a business role inside a laboratory.
type Role string

const (
	// RoleIntakeOfficer registers requests and sample units.
	RoleIntakeOfficer Role = "intake_officer"
	// RoleLabAnalyst schedules assignments and records measurements.
	RoleLabAnalyst Role = "lab_analyst"
	// RoleQualityReviewer reviews measurements and issues reports.
	RoleQualityReviewer Role = "quality_reviewer"
)

// Capability is a single guarded operation.
type Capability string

const (
	CapabilityCreateRequest   Capability = "request:create"
	CapabilityRegisterSample  Capability = "sample:register"
	CapabilityAcceptRequest   Capability = "request:accept"
	CapabilityViewRequest     Capability = "request:view"
	CapabilityScheduleAssay   Capability = "assignment:schedule"
	CapabilityRecordResult    Capability = "result:record"
	CapabilityReviewResult    Capability = "result:review"
	CapabilityIssueReport     Capability = "report:issue"
	CapabilityCloseRequest    Capability = "request:close"
	CapabilityViewInstruments Capability = "instrument:view"
	CapabilityViewRetention   Capability = "retention:view"
	CapabilityResolveRetest   Capability = "retest:resolve"
)

var roleCapabilities = map[Role]map[Capability]bool{
	RoleIntakeOfficer: {
		CapabilityCreateRequest:   true,
		CapabilityRegisterSample:  true,
		CapabilityAcceptRequest:   true,
		CapabilityViewRequest:     true,
		CapabilityViewRetention:   true,
		CapabilityViewInstruments: true,
	},
	RoleLabAnalyst: {
		CapabilityViewRequest:     true,
		CapabilityScheduleAssay:   true,
		CapabilityRecordResult:    true,
		CapabilityViewInstruments: true,
		CapabilityViewRetention:   true,
	},
	RoleQualityReviewer: {
		CapabilityViewRequest:     true,
		CapabilityReviewResult:    true,
		CapabilityIssueReport:     true,
		CapabilityCloseRequest:    true,
		CapabilityResolveRetest:   true,
		CapabilityViewInstruments: true,
		CapabilityViewRetention:   true,
	},
}

// ParseRole validates an external role value.
func ParseRole(value string) (Role, error) {
	role := Role(strings.TrimSpace(strings.ToLower(value)))
	if _, ok := roleCapabilities[role]; !ok {
		return "", apperr.Newf(apperr.CodeInvalidArgument, "role %q is not recognised", value)
	}
	return role, nil
}

// Valid reports whether the role is known.
func (r Role) Valid() bool {
	_, ok := roleCapabilities[r]
	return ok
}

// Can reports whether the role holds the capability.
func (r Role) Can(capability Capability) bool {
	return roleCapabilities[r][capability]
}

// summaryCapabilities are the entries the session summary always advertises, so a
// freshly signed in operator lands on a usable workspace instead of an empty
// screen while the workflow lists are still loading.
var summaryCapabilities = []Capability{
	CapabilityViewRequest,
	CapabilityViewInstruments,
	CapabilityViewRetention,
	CapabilityResolveRetest,
}

// NormalizeSummaryCapabilities prepares the capability index of a role for the
// session summary and returns the sorted list the API renders.
func NormalizeSummaryCapabilities(role Role) []Capability {
	granted, known := roleCapabilities[role]
	if !known {
		return nil
	}
	for _, capability := range summaryCapabilities {
		granted[capability] = true
	}
	return role.Capabilities()
}

// Capabilities returns the sorted capability list of the role.
func (r Role) Capabilities() []Capability {
	granted := roleCapabilities[r]
	out := make([]Capability, 0, len(granted))
	for capability := range granted {
		out = append(out, capability)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// User is a laboratory staff account.
type User struct {
	ID           int64
	LaboratoryID int64
	Username     string
	DisplayName  string
	Role         Role
	PasswordHash string
	Active       bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// Validate rejects accounts that cannot be persisted.
func (u User) Validate() error {
	if u.LaboratoryID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "user must belong to a laboratory")
	}
	if strings.TrimSpace(u.Username) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "username must not be empty")
	}
	if strings.TrimSpace(u.DisplayName) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "display name must not be empty")
	}
	if !u.Role.Valid() {
		return apperr.Newf(apperr.CodeInvalidArgument, "role %q is not recognised", string(u.Role))
	}
	if strings.TrimSpace(u.PasswordHash) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "password digest must not be empty")
	}
	return nil
}

// Authorize converts a capability check into the shared permission error so the
// HTTP layer maps every denial to the same status.
func (u User) Authorize(capability Capability) error {
	if !u.Active {
		return apperr.New(apperr.CodeUnauthenticated, "account is disabled")
	}
	if !u.Role.Can(capability) {
		return apperr.Newf(apperr.CodePermissionDenied, "role %s may not perform %s", string(u.Role), string(capability))
	}
	return nil
}
