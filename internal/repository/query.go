// Package repository declares the persistence contracts used by the service
// layer. The interfaces keep the domain and services free of SQL, and the shared
// query types give paging, filtering and sorting a single definition that both
// the HTTP layer and the SQLite implementation agree on.
package repository

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/domain/analysis"
	"github.com/vance1852/foodlab-assay-control/internal/domain/assay"
	"github.com/vance1852/foodlab-assay-control/internal/domain/audit"
	"github.com/vance1852/foodlab-assay-control/internal/domain/identity"
	"github.com/vance1852/foodlab-assay-control/internal/domain/notify"
	"github.com/vance1852/foodlab-assay-control/internal/domain/report"
	"github.com/vance1852/foodlab-assay-control/internal/domain/retention"
)

// Paging defaults keep unbounded list queries out of the API surface.
const (
	DefaultPageSize = 20
	MaxPageSize     = 100
)

// Page is a validated page selector.
type Page struct {
	Number int
	Size   int
}

// Normalize applies the defaults and rejects out-of-range selectors.
func (p Page) Normalize() (Page, error) {
	out := p
	if out.Number == 0 {
		out.Number = 1
	}
	if out.Size == 0 {
		out.Size = DefaultPageSize
	}
	if out.Number < 1 {
		return Page{}, apperr.New(apperr.CodeInvalidArgument, "page must be at least 1")
	}
	if out.Size < 1 || out.Size > MaxPageSize {
		return Page{}, apperr.Newf(apperr.CodeInvalidArgument, "page size must be between 1 and %d", MaxPageSize)
	}
	return out, nil
}

// Offset converts the page selector into a SQL offset.
func (p Page) Offset() int {
	return (p.Number - 1) * p.Size
}

// SortDirection is the ordering direction of a list query.
type SortDirection string

const (
	// SortAscending orders from the smallest value.
	SortAscending SortDirection = "asc"
	// SortDescending orders from the largest value.
	SortDescending SortDirection = "desc"
)

// Sort selects an ordering field and direction.
type Sort struct {
	Field     string
	Direction SortDirection
}

// Normalize validates the sort against the allowed field set.
func (s Sort) Normalize(allowed map[string]string, fallback string) (Sort, error) {
	out := s
	if strings.TrimSpace(out.Field) == "" {
		out.Field = fallback
	}
	if _, ok := allowed[out.Field]; !ok {
		return Sort{}, apperr.Newf(apperr.CodeInvalidArgument, "sort field %q is not supported", out.Field)
	}
	switch out.Direction {
	case "":
		out.Direction = SortAscending
	case SortAscending, SortDescending:
	default:
		return Sort{}, apperr.Newf(apperr.CodeInvalidArgument, "sort direction %q is not supported", string(out.Direction))
	}
	return out, nil
}

// RequestSortFields maps API sort fields to physical columns.
var RequestSortFields = map[string]string{
	"received_at": "received_at",
	"due_at":      "due_at",
	"code":        "code",
	"status":      "status",
}

// RequestFilter narrows a request listing.
type RequestFilter struct {
	LaboratoryID int64
	Statuses     []assay.RequestStatus
	ClientID     int64
	Category     string
	OverdueAt    *time.Time
}

// RequestQuery is a complete request listing request.
type RequestQuery struct {
	Filter RequestFilter
	Sort   Sort
	Page   Page
}

// Normalize validates the whole query.
func (q RequestQuery) Normalize() (RequestQuery, error) {
	out := q
	if out.Filter.LaboratoryID <= 0 {
		return RequestQuery{}, apperr.New(apperr.CodeInvalidArgument, "listing requires a laboratory scope")
	}
	page, err := out.Page.Normalize()
	if err != nil {
		return RequestQuery{}, err
	}
	sort, err := out.Sort.Normalize(RequestSortFields, "received_at")
	if err != nil {
		return RequestQuery{}, err
	}
	out.Page = page
	out.Sort = sort
	return out, nil
}

// RequestPage is one page of requests plus the total that matches the filter.
type RequestPage struct {
	Items    []assay.Request
	Total    int
	Page     int
	PageSize int
}

// PageBuffer recycles the backing array of a listing page. The workspace lists are
// the hottest read path of the platform, so the buffer keeps one page worth of rows
// allocated instead of growing a new slice for every request.
type PageBuffer struct {
	mu    sync.Mutex
	items []assay.Request
}

// Take returns an empty slice with room for size rows.
func (b *PageBuffer) Take(size int) []assay.Request {
	b.mu.Lock()
	defer b.mu.Unlock()
	if size < 0 {
		size = 0
	}
	if cap(b.items) < size {
		b.items = make([]assay.Request, 0, size)
	}
	b.items = b.items[:0]
	return b.items
}

// SequenceRepository hands out gap free business numbers per laboratory.
type SequenceRepository interface {
	Next(ctx context.Context, laboratoryID int64, name string) (int64, error)
}

// IdentityRepository persists laboratories, accounts and sessions.
type IdentityRepository interface {
	CreateLaboratory(ctx context.Context, lab identity.Laboratory) (identity.Laboratory, error)
	LaboratoryByCode(ctx context.Context, code string) (identity.Laboratory, error)
	LaboratoryByID(ctx context.Context, id int64) (identity.Laboratory, error)
	ListLaboratories(ctx context.Context) ([]identity.Laboratory, error)
	CreateUser(ctx context.Context, user identity.User) (identity.User, error)
	UserByUsername(ctx context.Context, laboratoryCode, username string) (identity.User, error)
	UserByID(ctx context.Context, id int64) (identity.User, error)
	SessionGeneration(ctx context.Context, userID int64) (int64, error)
	BumpSessionGeneration(ctx context.Context, userID int64) (int64, error)
	CreateSession(ctx context.Context, session identity.Session) (identity.Session, error)
	SessionByDigest(ctx context.Context, digest string) (identity.Session, error)
	TouchSession(ctx context.Context, sessionID int64, at time.Time) error
	RevokeSession(ctx context.Context, sessionID int64, at time.Time) error
	RevokeUserSessions(ctx context.Context, userID int64, at time.Time) (int64, error)
}

// RequestRepository persists clients and inspection requests.
type RequestRepository interface {
	CreateClient(ctx context.Context, client assay.Client) (assay.Client, error)
	ClientByCode(ctx context.Context, laboratoryID int64, code string) (assay.Client, error)
	CreateRequest(ctx context.Context, request assay.Request) (assay.Request, error)
	RequestByID(ctx context.Context, laboratoryID, id int64) (assay.Request, error)
	RequestByCode(ctx context.Context, laboratoryID int64, code string) (assay.Request, error)
	UpdateRequest(ctx context.Context, request assay.Request) (assay.Request, error)
	ListRequests(ctx context.Context, query RequestQuery) (RequestPage, error)
}

// SampleRepository persists sample units.
type SampleRepository interface {
	CreateSampleUnit(ctx context.Context, unit assay.SampleUnit) (assay.SampleUnit, error)
	SampleUnitByID(ctx context.Context, laboratoryID, id int64) (assay.SampleUnit, error)
	SampleUnitsByRequest(ctx context.Context, laboratoryID, requestID int64) ([]assay.SampleUnit, error)
	UpdateSampleUnit(ctx context.Context, unit assay.SampleUnit) (assay.SampleUnit, error)
}

// RetentionRepository persists retention slots and their capacity usage.
type RetentionRepository interface {
	CreateSlot(ctx context.Context, slot retention.Slot) (retention.Slot, error)
	SlotByID(ctx context.Context, laboratoryID, id int64) (retention.Slot, error)
	SlotByCode(ctx context.Context, laboratoryID int64, code string) (retention.Slot, error)
	ListSlots(ctx context.Context, laboratoryID int64) ([]retention.Slot, error)
	// ReserveSlot claims one position with a conditional update. It returns a
	// conflict when the observed version changed and an exhausted error when the
	// capacity is already consumed.
	ReserveSlot(ctx context.Context, laboratoryID, slotID int64, expectedVersion int64, at time.Time) (retention.Slot, error)
	ReleaseSlot(ctx context.Context, laboratoryID, slotID int64, at time.Time) (retention.Slot, error)
}

// AnalysisRepository persists methods, instruments, assignments and results.
type AnalysisRepository interface {
	CreateMethod(ctx context.Context, method analysis.Method) (analysis.Method, error)
	MethodByCode(ctx context.Context, code string) (analysis.Method, error)
	MethodByID(ctx context.Context, id int64) (analysis.Method, error)
	ListMethods(ctx context.Context) ([]analysis.Method, error)

	CreateInstrument(ctx context.Context, instrument analysis.Instrument) (analysis.Instrument, error)
	InstrumentByID(ctx context.Context, laboratoryID, id int64) (analysis.Instrument, error)
	InstrumentByCode(ctx context.Context, laboratoryID int64, code string) (analysis.Instrument, error)
	ListInstruments(ctx context.Context, laboratoryID int64) ([]analysis.Instrument, error)
	OccupyInstrument(ctx context.Context, laboratoryID, instrumentID, assignmentID, expectedVersion int64, at time.Time) (analysis.Instrument, error)
	ReleaseInstrument(ctx context.Context, laboratoryID, instrumentID, assignmentID int64, at time.Time) (analysis.Instrument, error)

	CreateAssignment(ctx context.Context, assignment analysis.Assignment) (analysis.Assignment, error)
	AssignmentByID(ctx context.Context, laboratoryID, id int64) (analysis.Assignment, error)
	AssignmentsByRequest(ctx context.Context, laboratoryID, requestID int64) ([]analysis.Assignment, error)
	UpdateAssignment(ctx context.Context, assignment analysis.Assignment) (analysis.Assignment, error)

	CreateResult(ctx context.Context, result analysis.Result) (analysis.Result, error)
	UpdateResult(ctx context.Context, result analysis.Result) (analysis.Result, error)
	LatestResultByAssignment(ctx context.Context, assignmentID int64) (analysis.Result, error)
	ResultsByRequest(ctx context.Context, laboratoryID, requestID int64) ([]analysis.Result, error)

	CreateRetestOrder(ctx context.Context, order analysis.RetestOrder) (analysis.RetestOrder, error)
	UpdateRetestOrder(ctx context.Context, order analysis.RetestOrder) (analysis.RetestOrder, error)
	RetestOrdersByRequest(ctx context.Context, laboratoryID, requestID int64) ([]analysis.RetestOrder, error)
}

// ReportRepository persists issued dispositions.
type ReportRepository interface {
	CreateDisposition(ctx context.Context, disposition report.Disposition) (report.Disposition, error)
	DispositionByRequest(ctx context.Context, laboratoryID, requestID int64) (report.Disposition, error)
	MarkClientNotified(ctx context.Context, dispositionID int64, at time.Time) error
}

// AuditRepository appends and reads the audit trail.
type AuditRepository interface {
	Append(ctx context.Context, event audit.Event) (audit.Event, error)
	ListByObject(ctx context.Context, laboratoryID int64, objectType, objectID string) ([]audit.Event, error)
	CountByAction(ctx context.Context, laboratoryID int64, action string) (int, error)
}

// NotificationRepository persists durable notification jobs.
type NotificationRepository interface {
	Enqueue(ctx context.Context, job notify.Job) (notify.Job, error)
	JobByID(ctx context.Context, id int64) (notify.Job, error)
	LeaseDue(ctx context.Context, owner string, limit int, now time.Time, leaseTTL time.Duration) ([]notify.Job, error)
	MarkSucceeded(ctx context.Context, jobID int64, at time.Time) error
	Reschedule(ctx context.Context, jobID int64, runAt time.Time, cause string, at time.Time) error
	MarkPermanentFailure(ctx context.Context, jobID int64, cause string, at time.Time) error
	CountByStatus(ctx context.Context, laboratoryID int64, status notify.JobStatus) (int, error)
	ListByKind(ctx context.Context, laboratoryID int64, kind string) ([]notify.Job, error)
}

// IdempotencyRecord is a persisted request fingerprint.
type IdempotencyRecord struct {
	ID           int64
	LaboratoryID int64
	Method       string
	Path         string
	Key          string
	Fingerprint  string
	Status       string
	ResponseBody string
	CreatedAt    time.Time
	CompletedAt  *time.Time
}

// IdempotencyRepository persists request fingerprints for replay protection.
type IdempotencyRepository interface {
	Reserve(ctx context.Context, record IdempotencyRecord) (IdempotencyRecord, bool, error)
	Complete(ctx context.Context, recordID int64, responseBody string, at time.Time) error
	Find(ctx context.Context, laboratoryID int64, method, path, key string) (IdempotencyRecord, error)
}

// Tx exposes every repository bound to one unit of work.
type Tx interface {
	Identity() IdentityRepository
	Requests() RequestRepository
	Samples() SampleRepository
	Retention() RetentionRepository
	Analysis() AnalysisRepository
	Reports() ReportRepository
	Audit() AuditRepository
	Notifications() NotificationRepository
	Idempotency() IdempotencyRepository
	Sequences() SequenceRepository
}

// Store is the persistence entry point. Read paths may use the store directly;
// every multi entity write must run inside RunInTx so a failure rolls back the
// whole business operation, including its audit trail.
type Store interface {
	Tx
	RunInTx(ctx context.Context, fn func(ctx context.Context, tx Tx) error) error
	Ping(ctx context.Context) error
	Close() error
}
