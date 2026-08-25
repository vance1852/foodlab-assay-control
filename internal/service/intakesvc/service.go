// Package intakesvc implements the intake chain: register an inspection request,
// store its sample units in the retention cabinet and accept the request for
// testing. Every write that touches more than one entity runs in a transaction
// together with its audit entry.
package intakesvc

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/auditlog"
	"github.com/vance1852/foodlab-assay-control/internal/clock"
	"github.com/vance1852/foodlab-assay-control/internal/domain/analysis"
	"github.com/vance1852/foodlab-assay-control/internal/domain/assay"
	"github.com/vance1852/foodlab-assay-control/internal/domain/audit"
	"github.com/vance1852/foodlab-assay-control/internal/domain/identity"
	"github.com/vance1852/foodlab-assay-control/internal/domain/report"
	"github.com/vance1852/foodlab-assay-control/internal/domain/retention"
	"github.com/vance1852/foodlab-assay-control/internal/repository"
	"github.com/vance1852/foodlab-assay-control/internal/reqctx"
)

// sequence names used for gap free business numbers.
const (
	sequenceRequest = "assay_request"
	sequenceSample  = "sample_unit"
)

// Service owns the intake use cases.
type Service struct {
	store repository.Store
	clock clock.Clock
}

// New builds the intake service.
func New(store repository.Store, clk clock.Clock) *Service {
	return &Service{store: store, clock: clk}
}

// CreateRequestInput describes a new inspection request.
type CreateRequestInput struct {
	ClientCode    string
	ClientName    string
	ContactName   string
	ContactPhone  string
	ProductName   string
	FoodCategory  string
	BatchNo       string
	Priority      string
	IntakeChannel string
}

// CreateRequest registers the request, allocating its business code from the
// laboratory sequence inside the same transaction as the audit entry.
func (s *Service) CreateRequest(ctx context.Context, in CreateRequestInput) (assay.Request, error) {
	principal, err := reqctx.Principal(ctx)
	if err != nil {
		return assay.Request{}, err
	}
	if err := principal.Authorize(identity.CapabilityCreateRequest); err != nil {
		return assay.Request{}, err
	}

	priority, err := assay.ParsePriority(in.Priority)
	if err != nil {
		return assay.Request{}, err
	}
	channel, err := assay.ParseIntakeChannel(in.IntakeChannel)
	if err != nil {
		return assay.Request{}, err
	}
	clientCode := strings.TrimSpace(in.ClientCode)
	if clientCode == "" {
		return assay.Request{}, apperr.New(apperr.CodeInvalidArgument, "client code is required")
	}
	if strings.TrimSpace(in.ProductName) == "" {
		return assay.Request{}, apperr.New(apperr.CodeInvalidArgument, "product name is required")
	}
	if strings.TrimSpace(in.FoodCategory) == "" {
		return assay.Request{}, apperr.New(apperr.CodeInvalidArgument, "food category is required")
	}

	laboratoryID := principal.LaboratoryID()
	laboratory, err := s.store.Identity().LaboratoryByID(ctx, laboratoryID)
	if err != nil {
		return assay.Request{}, err
	}

	now := s.clock.Now()
	created := assay.Request{}
	err = s.store.RunInTx(ctx, func(ctx context.Context, tx repository.Tx) error {
		client, err := s.resolveClient(ctx, tx, laboratoryID, clientCode, in, now)
		if err != nil {
			return err
		}
		sequence, err := tx.Sequences().Next(ctx, laboratoryID, sequenceRequest)
		if err != nil {
			return err
		}
		request := assay.Request{
			LaboratoryID:  laboratoryID,
			ClientID:      client.ID,
			Code:          fmt.Sprintf("%s-RQ-%s-%04d", strings.ToUpper(laboratory.Code), now.Format("20060102"), sequence),
			ProductName:   strings.TrimSpace(in.ProductName),
			FoodCategory:  strings.TrimSpace(in.FoodCategory),
			BatchNo:       strings.TrimSpace(in.BatchNo),
			IntakeChannel: channel,
			Priority:      priority,
			Status:        assay.StatusDraft,
			Version:       1,
			ReceivedAt:    now,
			DueAt:         now.Add(priority.MaxTurnaround()),
			CreatedAt:     now,
			UpdatedAt:     now,
		}
		stored, err := tx.Requests().CreateRequest(ctx, request)
		if err != nil {
			return err
		}
		created = stored
		recorder := auditlog.For(principal, now)
		return recorder.Success(ctx, tx.Audit(), audit.ActionRequestCreated, "assay_request", stored.ID,
			map[string]string{
				"code":     stored.Code,
				"client":   client.Code,
				"priority": string(stored.Priority),
				"channel":  string(stored.IntakeChannel),
			})
	})
	if err != nil {
		return assay.Request{}, err
	}
	return created, nil
}

// resolveClient returns the existing client or registers it on first contact.
func (s *Service) resolveClient(
	ctx context.Context,
	tx repository.Tx,
	laboratoryID int64,
	clientCode string,
	in CreateRequestInput,
	now time.Time,
) (assay.Client, error) {
	existing, err := tx.Requests().ClientByCode(ctx, laboratoryID, clientCode)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, apperr.ErrNotFound) {
		return assay.Client{}, err
	}
	name := strings.TrimSpace(in.ClientName)
	if name == "" {
		return assay.Client{}, apperr.Newf(apperr.CodeInvalidArgument,
			"client %s is unknown, so a client name is required", clientCode)
	}
	return tx.Requests().CreateClient(ctx, assay.Client{
		LaboratoryID: laboratoryID,
		Code:         clientCode,
		Name:         name,
		ContactName:  strings.TrimSpace(in.ContactName),
		ContactPhone: strings.TrimSpace(in.ContactPhone),
		CreatedAt:    now,
	})
}

// RegisterSampleInput describes one sample unit handed over with a request.
type RegisterSampleInput struct {
	RequestID   int64
	Description string
	MassGrams   int
	SlotCode    string
}

// SampleRegistration reports the stored unit and the slot that now holds it.
type SampleRegistration struct {
	Unit    assay.SampleUnit
	Slot    retention.Slot
	Request assay.Request
}

// RegisterSample stores one sample unit in a retention slot. The slot capacity is
// claimed with a conditional update, and the request version is advanced in the
// same transaction so a concurrent intake cannot lose either write.
func (s *Service) RegisterSample(ctx context.Context, in RegisterSampleInput) (SampleRegistration, error) {
	principal, err := reqctx.Principal(ctx)
	if err != nil {
		return SampleRegistration{}, err
	}
	if err := principal.Authorize(identity.CapabilityRegisterSample); err != nil {
		return SampleRegistration{}, err
	}
	if in.RequestID <= 0 {
		return SampleRegistration{}, apperr.New(apperr.CodeInvalidArgument, "request identifier is required")
	}
	if strings.TrimSpace(in.SlotCode) == "" {
		return SampleRegistration{}, apperr.New(apperr.CodeInvalidArgument, "retention slot code is required")
	}

	laboratoryID := principal.LaboratoryID()
	now := s.clock.Now()
	out := SampleRegistration{}

	err = s.store.RunInTx(ctx, func(ctx context.Context, tx repository.Tx) error {
		request, err := tx.Requests().RequestByID(ctx, laboratoryID, in.RequestID)
		if err != nil {
			return err
		}
		if request.Status != assay.StatusDraft {
			return apperr.Newf(apperr.CodeFailedPrecondition,
				"request %s no longer accepts new sample units in state %s", request.Code, string(request.Status))
		}
		slot, err := tx.Retention().SlotByCode(ctx, laboratoryID, strings.TrimSpace(in.SlotCode))
		if err != nil {
			return err
		}
		if !slot.TemperatureFits(request.FoodCategory) {
			return apperr.Newf(apperr.CodeFailedPrecondition,
				"retention slot %s at %dC cannot store category %s",
				slot.Code, slot.TemperatureC, request.FoodCategory)
		}

		sequence, err := tx.Sequences().Next(ctx, laboratoryID, sequenceSample)
		if err != nil {
			return err
		}
		unit := assay.SampleUnit{
			RequestID:    request.ID,
			LaboratoryID: laboratoryID,
			Code:         fmt.Sprintf("%s-S%04d", request.Code, sequence),
			Description:  strings.TrimSpace(in.Description),
			MassGrams:    in.MassGrams,
			Status:       assay.SampleRegistered,
			CreatedAt:    now,
			UpdatedAt:    now,
		}
		if err := unit.Validate(); err != nil {
			return err
		}
		reserved, err := tx.Retention().ReserveSlot(ctx, laboratoryID, slot.ID, slot.Version, now)
		if err != nil {
			return err
		}
		if err := unit.Store(reserved.ID, now); err != nil {
			return err
		}
		stored, err := tx.Samples().CreateSampleUnit(ctx, unit)
		if err != nil {
			return err
		}

		request.UpdatedAt = now
		updated, err := tx.Requests().UpdateRequest(ctx, request)
		if err != nil {
			return err
		}

		out = SampleRegistration{Unit: stored, Slot: reserved, Request: updated}
		recorder := auditlog.For(principal, now)
		return recorder.Success(ctx, tx.Audit(), audit.ActionSampleRegistered, "sample_unit", stored.ID,
			map[string]string{
				"request":    request.Code,
				"slot":       reserved.Code,
				"mass_grams": strconv.Itoa(stored.MassGrams),
			})
	})
	if err != nil {
		return SampleRegistration{}, err
	}
	return out, nil
}

// AcceptRequest closes intake and opens the request for scheduling. At least one
// stored sample unit is required, because an accepted request without custody
// would let the laboratory schedule work on material it does not hold.
func (s *Service) AcceptRequest(ctx context.Context, requestID int64) (assay.Request, error) {
	principal, err := reqctx.Principal(ctx)
	if err != nil {
		return assay.Request{}, err
	}
	if err := principal.Authorize(identity.CapabilityAcceptRequest); err != nil {
		return assay.Request{}, err
	}

	laboratoryID := principal.LaboratoryID()
	now := s.clock.Now()
	accepted := assay.Request{}

	err = s.store.RunInTx(ctx, func(ctx context.Context, tx repository.Tx) error {
		request, err := tx.Requests().RequestByID(ctx, laboratoryID, requestID)
		if err != nil {
			return err
		}
		units, err := tx.Samples().SampleUnitsByRequest(ctx, laboratoryID, request.ID)
		if err != nil {
			return err
		}
		stored := 0
		for _, unit := range units {
			if unit.OccupiesSlot() {
				stored++
			}
		}
		if stored == 0 {
			return apperr.Newf(apperr.CodeFailedPrecondition,
				"request %s cannot be accepted before a sample unit is stored", request.Code)
		}
		if err := request.Transition(assay.StatusAccepted, now); err != nil {
			return err
		}
		updated, err := tx.Requests().UpdateRequest(ctx, request)
		if err != nil {
			return err
		}
		accepted = updated
		recorder := auditlog.For(principal, now)
		return recorder.Success(ctx, tx.Audit(), audit.ActionRequestAccepted, "assay_request", updated.ID,
			map[string]string{
				"code":         updated.Code,
				"sample_units": strconv.Itoa(stored),
			})
	})
	if err != nil {
		return assay.Request{}, err
	}
	return accepted, nil
}

// ListRequests returns a page of requests scoped to the caller laboratory.
func (s *Service) ListRequests(ctx context.Context, query repository.RequestQuery) (repository.RequestPage, error) {
	principal, err := reqctx.Principal(ctx)
	if err != nil {
		return repository.RequestPage{}, err
	}
	if err := principal.Authorize(identity.CapabilityViewRequest); err != nil {
		return repository.RequestPage{}, err
	}
	query.Filter.LaboratoryID = principal.LaboratoryID()
	return s.store.Requests().ListRequests(ctx, query)
}

// RequestDetail is the aggregated view of one request.
type RequestDetail struct {
	Request     assay.Request
	Samples     []assay.SampleUnit
	Assignments []analysis.Assignment
	Results     []analysis.Result
	Retests     []analysis.RetestOrder
	Disposition *report.Disposition
}

// GetRequest loads a request with every related entity the operator needs.
func (s *Service) GetRequest(ctx context.Context, requestID int64) (RequestDetail, error) {
	principal, err := reqctx.Principal(ctx)
	if err != nil {
		return RequestDetail{}, err
	}
	if err := principal.Authorize(identity.CapabilityViewRequest); err != nil {
		return RequestDetail{}, err
	}
	laboratoryID := principal.LaboratoryID()

	request, err := s.store.Requests().RequestByID(ctx, laboratoryID, requestID)
	if err != nil {
		return RequestDetail{}, err
	}
	samples, err := s.store.Samples().SampleUnitsByRequest(ctx, laboratoryID, request.ID)
	if err != nil {
		return RequestDetail{}, err
	}
	assignments, err := s.store.Analysis().AssignmentsByRequest(ctx, laboratoryID, request.ID)
	if err != nil {
		return RequestDetail{}, err
	}
	results, err := s.store.Analysis().ResultsByRequest(ctx, laboratoryID, request.ID)
	if err != nil {
		return RequestDetail{}, err
	}
	retests, err := s.store.Analysis().RetestOrdersByRequest(ctx, laboratoryID, request.ID)
	if err != nil {
		return RequestDetail{}, err
	}
	detail := RequestDetail{
		Request:     request,
		Samples:     samples,
		Assignments: assignments,
		Results:     results,
		Retests:     retests,
	}
	disposition, err := s.store.Reports().DispositionByRequest(ctx, laboratoryID, request.ID)
	switch {
	case err == nil:
		detail.Disposition = &disposition
	case errors.Is(err, apperr.ErrNotFound):
	default:
		return RequestDetail{}, err
	}
	return detail, nil
}

// ListRetentionSlots returns the retention cabinet state.
func (s *Service) ListRetentionSlots(ctx context.Context) ([]retention.Slot, error) {
	principal, err := reqctx.Principal(ctx)
	if err != nil {
		return nil, err
	}
	if err := principal.Authorize(identity.CapabilityViewRetention); err != nil {
		return nil, err
	}
	return s.store.Retention().ListSlots(ctx, principal.LaboratoryID())
}
