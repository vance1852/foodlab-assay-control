// Package auditlog builds audit events from the request context so services do
// not repeat actor, role and correlation plumbing. Events are always appended
// through the transaction of the business change they describe.
package auditlog

import (
	"context"
	"strconv"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/domain/audit"
	"github.com/vance1852/foodlab-assay-control/internal/domain/identity"
	"github.com/vance1852/foodlab-assay-control/internal/repository"
	"github.com/vance1852/foodlab-assay-control/internal/reqctx"
)

// Entry describes one audited change.
type Entry struct {
	Action     string
	ObjectType string
	ObjectID   string
	Outcome    audit.Outcome
	Detail     map[string]string
}

// Recorder appends audit events for a principal.
type Recorder struct {
	principal identity.Principal
	now       time.Time
}

// For builds a recorder bound to the caller and the operation timestamp.
func For(principal identity.Principal, now time.Time) Recorder {
	return Recorder{principal: principal, now: now}
}

// Append writes the entry through the given repository set.
func (r Recorder) Append(ctx context.Context, repo repository.AuditRepository, entry Entry) error {
	event := audit.Event{
		LaboratoryID: r.principal.LaboratoryID(),
		ActorID:      r.principal.User.ID,
		ActorRole:    string(r.principal.User.Role),
		Action:       entry.Action,
		ObjectType:   entry.ObjectType,
		ObjectID:     entry.ObjectID,
		Outcome:      entry.Outcome,
		RequestID:    reqctx.RequestID(ctx),
		Detail:       entry.Detail,
		OccurredAt:   r.now,
	}
	if event.Outcome == "" {
		event.Outcome = audit.OutcomeSuccess
	}
	_, err := repo.Append(ctx, event)
	return err
}

// Success is the common case helper.
func (r Recorder) Success(
	ctx context.Context,
	repo repository.AuditRepository,
	action, objectType string,
	objectID int64,
	detail map[string]string,
) error {
	return r.Append(ctx, repo, Entry{
		Action:     action,
		ObjectType: objectType,
		ObjectID:   strconv.FormatInt(objectID, 10),
		Outcome:    audit.OutcomeSuccess,
		Detail:     detail,
	})
}

// SystemEntry appends an event that has no interactive actor, for example a
// background worker outcome.
func SystemEntry(
	ctx context.Context,
	repo repository.AuditRepository,
	laboratoryID int64,
	now time.Time,
	entry Entry,
) error {
	event := audit.Event{
		LaboratoryID: laboratoryID,
		ActorID:      0,
		ActorRole:    "system",
		Action:       entry.Action,
		ObjectType:   entry.ObjectType,
		ObjectID:     entry.ObjectID,
		Outcome:      entry.Outcome,
		RequestID:    reqctx.RequestID(ctx),
		Detail:       entry.Detail,
		OccurredAt:   now,
	}
	if event.Outcome == "" {
		event.Outcome = audit.OutcomeSuccess
	}
	_, err := repo.Append(ctx, event)
	return err
}
