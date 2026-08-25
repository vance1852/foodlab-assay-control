// Package audit defines the persisted audit trail. Audit events are written in
// the same transaction as the business change they describe, so a rolled back
// operation never leaves an orphan trail entry.
package audit

import (
	"sort"
	"strings"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
)

// Outcome is the recorded result of an audited action.
type Outcome string

const (
	// OutcomeSuccess marks a completed action.
	OutcomeSuccess Outcome = "success"
	// OutcomeRejected marks an action refused by a business rule.
	OutcomeRejected Outcome = "rejected"
	// OutcomeFailed marks an action that failed unexpectedly.
	OutcomeFailed Outcome = "failed"
)

// Action names are stable strings shared with the audit consumers.
const (
	ActionLogin              = "identity.login"
	ActionLogout             = "identity.logout"
	ActionRequestCreated     = "request.created"
	ActionRequestAccepted    = "request.accepted"
	ActionRequestClosed      = "request.closed"
	ActionSampleRegistered   = "sample.registered"
	ActionAssignmentCreated  = "assignment.created"
	ActionResultRecorded     = "result.recorded"
	ActionResultReviewed     = "result.reviewed"
	ActionRetestOpened       = "retest.opened"
	ActionRetestResolved     = "retest.resolved"
	ActionReportIssued       = "report.issued"
	ActionNotificationFailed = "notification.failed"
)

// Event is one audit trail entry.
type Event struct {
	ID           int64
	LaboratoryID int64
	ActorID      int64
	ActorRole    string
	Action       string
	ObjectType   string
	ObjectID     string
	Outcome      Outcome
	RequestID    string
	Detail       map[string]string
	OccurredAt   time.Time
}

// Validate rejects events that cannot be persisted.
func (e Event) Validate() error {
	if e.LaboratoryID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "audit event must belong to a laboratory")
	}
	if strings.TrimSpace(e.Action) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "audit action must not be empty")
	}
	if strings.TrimSpace(e.ObjectType) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "audit object type must not be empty")
	}
	switch e.Outcome {
	case OutcomeSuccess, OutcomeRejected, OutcomeFailed:
	default:
		return apperr.Newf(apperr.CodeInvalidArgument, "audit outcome %q is not recognised", string(e.Outcome))
	}
	if e.OccurredAt.IsZero() {
		return apperr.New(apperr.CodeInvalidArgument, "audit timestamp must be set")
	}
	return nil
}

// DetailKeys returns the sorted detail keys, which keeps the serialised payload
// deterministic for comparisons and for the audit export.
func (e Event) DetailKeys() []string {
	keys := make([]string, 0, len(e.Detail))
	for key := range e.Detail {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// CloneDetail returns an independent copy of the detail map so a caller cannot
// mutate an event that was already handed to the repository.
func (e Event) CloneDetail() map[string]string {
	if len(e.Detail) == 0 {
		return nil
	}
	out := make(map[string]string, len(e.Detail))
	for key, value := range e.Detail {
		out[key] = value
	}
	return out
}
