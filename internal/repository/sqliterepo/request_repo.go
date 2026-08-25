package sqliterepo

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/domain/assay"
	"github.com/vance1852/foodlab-assay-control/internal/repository"
)

type requestRepo struct {
	q queryer
}

const clientColumns = `id, laboratory_id, code, name, contact_name, contact_phone, created_at`

func (r requestRepo) CreateClient(ctx context.Context, client assay.Client) (assay.Client, error) {
	if err := client.Validate(); err != nil {
		return assay.Client{}, err
	}
	result, err := r.q.ExecContext(ctx, `
		INSERT INTO clients (laboratory_id, code, name, contact_name, contact_phone, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		client.LaboratoryID, client.Code, client.Name, client.ContactName, client.ContactPhone,
		timeText(client.CreatedAt),
	)
	if err != nil {
		return assay.Client{}, mapError(err, "client")
	}
	id, err := result.LastInsertId()
	if err != nil {
		return assay.Client{}, mapError(err, "client")
	}
	client.ID = id
	return client, nil
}

func (r requestRepo) ClientByCode(ctx context.Context, laboratoryID int64, code string) (assay.Client, error) {
	row := r.q.QueryRowContext(ctx,
		`SELECT `+clientColumns+` FROM clients WHERE laboratory_id = ? AND code = ?`,
		laboratoryID, code)
	var (
		client    assay.Client
		createdAt string
	)
	err := row.Scan(&client.ID, &client.LaboratoryID, &client.Code, &client.Name,
		&client.ContactName, &client.ContactPhone, &createdAt)
	if err != nil {
		return assay.Client{}, mapError(err, "client")
	}
	created, err := parseTime(createdAt, "client")
	if err != nil {
		return assay.Client{}, err
	}
	client.CreatedAt = created
	return client, nil
}

const requestColumns = `id, laboratory_id, client_id, code, product_name, food_category, batch_no,
	intake_channel, priority, status, version, received_at, due_at, report_no, created_at, updated_at, closed_at`

func (r requestRepo) CreateRequest(ctx context.Context, request assay.Request) (assay.Request, error) {
	if err := request.Validate(); err != nil {
		return assay.Request{}, err
	}
	if request.Version == 0 {
		request.Version = 1
	}
	result, err := r.q.ExecContext(ctx, `
		INSERT INTO assay_requests (laboratory_id, client_id, code, product_name, food_category, batch_no,
			intake_channel, priority, status, version, received_at, due_at, report_no, created_at, updated_at, closed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		request.LaboratoryID, request.ClientID, request.Code, request.ProductName, request.FoodCategory,
		request.BatchNo, string(request.IntakeChannel), string(request.Priority), string(request.Status),
		request.Version, timeText(request.ReceivedAt), timeText(request.DueAt), request.ReportNo,
		timeText(request.CreatedAt), timeText(request.UpdatedAt), nullTimeText(request.ClosedAt),
	)
	if err != nil {
		return assay.Request{}, mapError(err, "inspection request")
	}
	id, err := result.LastInsertId()
	if err != nil {
		return assay.Request{}, mapError(err, "inspection request")
	}
	request.ID = id
	return request, nil
}

func (r requestRepo) RequestByID(ctx context.Context, laboratoryID, id int64) (assay.Request, error) {
	row := r.q.QueryRowContext(ctx,
		`SELECT `+requestColumns+` FROM assay_requests WHERE laboratory_id = ? AND id = ?`,
		laboratoryID, id)
	return scanRequestRow(row)
}

func (r requestRepo) RequestByCode(ctx context.Context, laboratoryID int64, code string) (assay.Request, error) {
	row := r.q.QueryRowContext(ctx,
		`SELECT `+requestColumns+` FROM assay_requests WHERE laboratory_id = ? AND code = ?`,
		laboratoryID, code)
	return scanRequestRow(row)
}

// UpdateRequest applies an optimistic update. The version carried by the caller
// must still be the stored one, otherwise a concurrent writer already advanced
// the request and the caller must reload instead of overwriting.
func (r requestRepo) UpdateRequest(ctx context.Context, request assay.Request) (assay.Request, error) {
	if request.ID <= 0 {
		return assay.Request{}, apperr.New(apperr.CodeInvalidArgument, "request identifier is required")
	}
	if err := request.Validate(); err != nil {
		return assay.Request{}, err
	}
	next := request.Version + 1
	result, err := r.q.ExecContext(ctx, `
		UPDATE assay_requests
		SET client_id = ?, product_name = ?, food_category = ?, batch_no = ?, intake_channel = ?,
			priority = ?, status = ?, version = ?, received_at = ?, due_at = ?, report_no = ?,
			updated_at = ?, closed_at = ?
		WHERE id = ? AND laboratory_id = ? AND version = ?`,
		request.ClientID, request.ProductName, request.FoodCategory, request.BatchNo,
		string(request.IntakeChannel), string(request.Priority), string(request.Status), next,
		timeText(request.ReceivedAt), timeText(request.DueAt), request.ReportNo,
		timeText(request.UpdatedAt), nullTimeText(request.ClosedAt),
		request.ID, request.LaboratoryID, request.Version,
	)
	if err != nil {
		return assay.Request{}, mapError(err, "inspection request")
	}
	count, err := affectedRows(result, "inspection request")
	if err != nil {
		return assay.Request{}, err
	}
	if count == 0 {
		return assay.Request{}, apperr.Newf(apperr.CodeConflict,
			"inspection request %s was modified concurrently", request.Code)
	}
	request.Version = next
	return request, nil
}

// ListRequests returns one page plus the total count. Both statements build their
// predicate from the same filter, so the page and the total can never describe
// different result sets.
func (r requestRepo) ListRequests(ctx context.Context, query repository.RequestQuery) (repository.RequestPage, error) {
	normalized, err := query.Normalize()
	if err != nil {
		return repository.RequestPage{}, err
	}
	where, args := requestPredicate(normalized.Filter)

	var total int
	countStatement := `SELECT COUNT(*) FROM assay_requests` + where
	if err := r.q.QueryRowContext(ctx, countStatement, args...).Scan(&total); err != nil {
		return repository.RequestPage{}, mapError(err, "inspection request page")
	}

	column := repository.RequestSortFields[normalized.Sort.Field]
	direction := "ASC"
	if normalized.Sort.Direction == repository.SortDescending {
		direction = "DESC"
	}
	listStatement := fmt.Sprintf(
		`SELECT %s FROM assay_requests%s ORDER BY %s %s, id %s LIMIT ? OFFSET ?`,
		requestColumns, where, column, direction, direction,
	)
	listArgs := append(append([]any{}, args...), normalized.Page.Size, normalized.Page.Offset())

	rows, err := r.q.QueryContext(ctx, listStatement, listArgs...)
	if err != nil {
		return repository.RequestPage{}, mapError(err, "inspection request page")
	}
	defer rows.Close()

	// Allocate a fresh slice per page. A shared, recycled backing array would
	// alias across concurrent listings: a second page's rows would overwrite the
	// first page's slice while operators were still reading it, so two pages
	// showed the same records and the same request appeared on different pages.
	items := make([]assay.Request, 0, normalized.Page.Size)
	for rows.Next() {
		request, err := scanRequest(rows)
		if err != nil {
			return repository.RequestPage{}, err
		}
		items = append(items, request)
	}
	if err := rows.Err(); err != nil {
		return repository.RequestPage{}, mapError(err, "inspection request page")
	}
	return repository.RequestPage{
		Items:    items,
		Total:    total,
		Page:     normalized.Page.Number,
		PageSize: normalized.Page.Size,
	}, nil
}

// requestPredicate builds the shared WHERE clause of the list and count queries.
func requestPredicate(filter repository.RequestFilter) (string, []any) {
	clauses := []string{"laboratory_id = ?"}
	args := []any{filter.LaboratoryID}

	if len(filter.Statuses) > 0 {
		placeholders := make([]string, 0, len(filter.Statuses))
		for _, status := range filter.Statuses {
			placeholders = append(placeholders, "?")
			args = append(args, string(status))
		}
		clauses = append(clauses, "status IN ("+strings.Join(placeholders, ", ")+")")
	}
	if filter.ClientID > 0 {
		clauses = append(clauses, "client_id = ?")
		args = append(args, filter.ClientID)
	}
	if strings.TrimSpace(filter.Category) != "" {
		clauses = append(clauses, "food_category = ?")
		args = append(args, strings.TrimSpace(filter.Category))
	}
	if filter.OverdueAt != nil {
		clauses = append(clauses, "due_at <= ?")
		clauses = append(clauses, "status NOT IN ('reported', 'closed', 'cancelled')")
		args = append(args, timeText(*filter.OverdueAt))
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanRequestRow(row *sql.Row) (assay.Request, error) {
	return scanRequest(row)
}

func scanRequest(scanner rowScanner) (assay.Request, error) {
	var (
		request    assay.Request
		channel    string
		priority   string
		status     string
		receivedAt string
		dueAt      string
		createdAt  string
		updatedAt  string
		closedAt   sql.NullString
	)
	err := scanner.Scan(&request.ID, &request.LaboratoryID, &request.ClientID, &request.Code,
		&request.ProductName, &request.FoodCategory, &request.BatchNo, &channel, &priority, &status,
		&request.Version, &receivedAt, &dueAt, &request.ReportNo, &createdAt, &updatedAt, &closedAt)
	if err != nil {
		return assay.Request{}, mapError(err, "inspection request")
	}
	received, err := parseTime(receivedAt, "inspection request")
	if err != nil {
		return assay.Request{}, err
	}
	due, err := parseTime(dueAt, "inspection request")
	if err != nil {
		return assay.Request{}, err
	}
	created, err := parseTime(createdAt, "inspection request")
	if err != nil {
		return assay.Request{}, err
	}
	updated, err := parseTime(updatedAt, "inspection request")
	if err != nil {
		return assay.Request{}, err
	}
	closed, err := parseNullTime(closedAt, "inspection request")
	if err != nil {
		return assay.Request{}, err
	}
	request.IntakeChannel = assay.IntakeChannel(channel)
	request.Priority = assay.Priority(priority)
	request.Status = assay.RequestStatus(status)
	request.ReceivedAt = received
	request.DueAt = due
	request.CreatedAt = created
	request.UpdatedAt = updated
	request.ClosedAt = closed
	return request, nil
}
