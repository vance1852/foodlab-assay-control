package sqliterepo

import (
	"context"
	"encoding/json"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/domain/audit"
)

type auditRepo struct {
	q queryer
}

const auditColumns = `id, laboratory_id, actor_id, actor_role, action, object_type, object_id,
	outcome, request_id, detail, occurred_at`

// Append writes one audit row. The detail map is serialised with sorted keys so
// the persisted payload is stable and comparable across runs.
func (r auditRepo) Append(ctx context.Context, event audit.Event) (audit.Event, error) {
	if err := event.Validate(); err != nil {
		return audit.Event{}, err
	}
	detail, err := marshalDetail(event)
	if err != nil {
		return audit.Event{}, err
	}
	result, err := r.q.ExecContext(ctx, `
		INSERT INTO audit_events (laboratory_id, actor_id, actor_role, action, object_type, object_id,
			outcome, request_id, detail, occurred_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		event.LaboratoryID, event.ActorID, event.ActorRole, event.Action, event.ObjectType,
		event.ObjectID, string(event.Outcome), event.RequestID, detail, timeText(event.OccurredAt),
	)
	if err != nil {
		return audit.Event{}, mapError(err, "audit event")
	}
	id, err := result.LastInsertId()
	if err != nil {
		return audit.Event{}, mapError(err, "audit event")
	}
	event.ID = id
	// The stored event owns its own copy of the detail map, so a caller that keeps
	// mutating the original map cannot change what the trail reports.
	event.Detail = event.CloneDetail()
	return event, nil
}

func (r auditRepo) ListByObject(ctx context.Context, laboratoryID int64, objectType, objectID string) ([]audit.Event, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT `+auditColumns+` FROM audit_events
		 WHERE laboratory_id = ? AND object_type = ? AND object_id = ?
		 ORDER BY id ASC`,
		laboratoryID, objectType, objectID)
	if err != nil {
		return nil, mapError(err, "audit event list")
	}
	defer rows.Close()

	events := make([]audit.Event, 0, 8)
	for rows.Next() {
		event, err := scanAuditEvent(rows)
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, mapError(err, "audit event list")
	}
	return events, nil
}

func (r auditRepo) CountByAction(ctx context.Context, laboratoryID int64, action string) (int, error) {
	var total int
	err := r.q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM audit_events WHERE laboratory_id = ? AND action = ?`,
		laboratoryID, action).Scan(&total)
	if err != nil {
		return 0, mapError(err, "audit event count")
	}
	return total, nil
}

func marshalDetail(event audit.Event) (string, error) {
	if len(event.Detail) == 0 {
		return "{}", nil
	}
	ordered := make(map[string]string, len(event.Detail))
	for _, key := range event.DetailKeys() {
		ordered[key] = event.Detail[key]
	}
	encoded, err := json.Marshal(ordered)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeInternal, "audit detail is not serialisable", err)
	}
	return string(encoded), nil
}

func scanAuditEvent(scanner rowScanner) (audit.Event, error) {
	var (
		event      audit.Event
		outcome    string
		detail     string
		occurredAt string
	)
	err := scanner.Scan(&event.ID, &event.LaboratoryID, &event.ActorID, &event.ActorRole, &event.Action,
		&event.ObjectType, &event.ObjectID, &outcome, &event.RequestID, &detail, &occurredAt)
	if err != nil {
		return audit.Event{}, mapError(err, "audit event")
	}
	occurred, err := parseTime(occurredAt, "audit event")
	if err != nil {
		return audit.Event{}, err
	}
	parsed := map[string]string{}
	if detail != "" && detail != "{}" {
		if err := json.Unmarshal([]byte(detail), &parsed); err != nil {
			return audit.Event{}, apperr.Wrap(apperr.CodeInternal, "audit detail is not readable", err)
		}
	}
	event.Outcome = audit.Outcome(outcome)
	event.OccurredAt = occurred
	if len(parsed) > 0 {
		event.Detail = parsed
	}
	return event, nil
}
