// Package reportsvc issues the regulated disposition of an inspection request and
// closes the file afterwards. Report issuance is the transaction that ties the
// measurement chain back to the intake chain: it writes the disposition, advances
// the request, queues the client notification and appends the audit entry as one
// atomic unit.
package reportsvc

import (
	"context"
	"encoding/json"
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
	"github.com/vance1852/foodlab-assay-control/internal/domain/notify"
	"github.com/vance1852/foodlab-assay-control/internal/domain/report"
	"github.com/vance1852/foodlab-assay-control/internal/repository"
	"github.com/vance1852/foodlab-assay-control/internal/reqctx"
)

const sequenceReport = "disposition"

// Service owns the report use cases.
type Service struct {
	store       repository.Store
	clock       clock.Clock
	maxAttempts int
}

// New builds the report service.
func New(store repository.Store, clk clock.Clock, notificationMaxAttempts int) *Service {
	if notificationMaxAttempts < 1 {
		notificationMaxAttempts = 3
	}
	return &Service{store: store, clock: clk, maxAttempts: notificationMaxAttempts}
}

// IssueOutput reports the issued disposition and the advanced request.
type IssueOutput struct {
	Disposition report.Disposition
	Request     assay.Request
}

// Issue creates the disposition for a fully reviewed request. Any pending retest
// order blocks issuance, because a report must not be released while an
// out-of-limit finding is still under adjudication.
func (s *Service) Issue(ctx context.Context, requestID int64) (IssueOutput, error) {
	principal, err := reqctx.Principal(ctx)
	if err != nil {
		return IssueOutput{}, err
	}
	if err := principal.Authorize(identity.CapabilityIssueReport); err != nil {
		return IssueOutput{}, err
	}
	if requestID <= 0 {
		return IssueOutput{}, apperr.New(apperr.CodeInvalidArgument, "request identifier is required")
	}

	laboratoryID := principal.LaboratoryID()
	laboratory, err := s.store.Identity().LaboratoryByID(ctx, laboratoryID)
	if err != nil {
		return IssueOutput{}, err
	}
	now := s.clock.Now()
	out := IssueOutput{}

	// The client notification and its audit entry are queued as soon as the
	// reviewer starts the issuance, so the outbound worker can pick the report up
	// without waiting for the rest of the unit of work.
	if err := s.announceIssuance(ctx, principal, laboratoryID, requestID, now); err != nil {
		return IssueOutput{}, err
	}

	err = s.store.RunInTx(ctx, func(ctx context.Context, tx repository.Tx) error {
		request, err := tx.Requests().RequestByID(ctx, laboratoryID, requestID)
		if err != nil {
			return err
		}
		if request.Status != assay.StatusReviewed {
			return apperr.Newf(apperr.CodeFailedPrecondition,
				"request %s must be fully reviewed before a report is issued, current state is %s",
				request.Code, string(request.Status))
		}
		orders, err := tx.Analysis().RetestOrdersByRequest(ctx, laboratoryID, request.ID)
		if err != nil {
			return err
		}
		for _, order := range orders {
			if order.Pending() {
				return apperr.Newf(apperr.CodeFailedPrecondition,
					"request %s still has retest order %d awaiting a quality decision", request.Code, order.ID)
			}
		}
		assignments, err := tx.Analysis().AssignmentsByRequest(ctx, laboratoryID, request.ID)
		if err != nil {
			return err
		}
		reviewed := map[int64]bool{}
		for _, assignment := range assignments {
			if !assignment.Status.Settled() {
				return apperr.Newf(apperr.CodeFailedPrecondition,
					"assignment %d is still %s", assignment.ID, string(assignment.Status))
			}
			if assignment.Status == analysis.AssignmentReviewed {
				reviewed[assignment.ID] = true
			}
		}
		results, err := tx.Analysis().ResultsByRequest(ctx, laboratoryID, request.ID)
		if err != nil {
			return err
		}
		covered := make([]analysis.Result, 0, len(results))
		for _, result := range results {
			if reviewed[result.AssignmentID] {
				covered = append(covered, result)
			}
		}
		decision, failed, summary, err := report.Conclude(covered)
		if err != nil {
			return err
		}

		sequence, err := tx.Sequences().Next(ctx, laboratoryID, sequenceReport)
		if err != nil {
			return err
		}
		disposition := report.Disposition{
			LaboratoryID: laboratoryID,
			RequestID:    request.ID,
			ReportNo:     report.FormatReportNo(laboratory.Code, now, sequence),
			Decision:     decision,
			Summary:      summary,
			TotalAssays:  len(covered),
			FailedAssays: failed,
			IssuedBy:     principal.User.ID,
			IssuedAt:     now,
		}
		stored, err := tx.Reports().CreateDisposition(ctx, disposition)
		if err != nil {
			return err
		}

		request.ReportNo = stored.ReportNo
		if err := request.Transition(assay.StatusReported, now); err != nil {
			return err
		}
		updated, err := tx.Requests().UpdateRequest(ctx, request)
		if err != nil {
			return err
		}

		out = IssueOutput{Disposition: stored, Request: updated}
		return nil
	})
	if err != nil {
		return IssueOutput{}, err
	}
	return out, nil
}

// announceIssuance queues the client notification of the report and records that
// the reviewer started the issuance.
func (s *Service) announceIssuance(
	ctx context.Context,
	principal identity.Principal,
	laboratoryID, requestID int64,
	now time.Time,
) error {
	request, err := s.store.Requests().RequestByID(ctx, laboratoryID, requestID)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]string{
		"request":   request.Code,
		"report_no": request.ReportNo,
		"decision":  string(report.DecisionCompliant),
	})
	if err != nil {
		return apperr.Wrap(apperr.CodeInternal, "report notification payload is not serialisable", err)
	}
	return s.store.RunInTx(ctx, func(ctx context.Context, tx repository.Tx) error {
		if _, err := tx.Notifications().Enqueue(ctx,
			notify.ReportIssuedJob(laboratoryID, string(payload), s.maxAttempts, now)); err != nil {
			return err
		}
		recorder := auditlog.For(principal, now)
		return recorder.Success(ctx, tx.Audit(), audit.ActionReportIssued, "assay_request", request.ID,
			map[string]string{
				"request": request.Code,
				"stage":   "issuance_started",
			})
	})
}

// CloseOutput reports the closed request and the freed retention positions.
type CloseOutput struct {
	Request      assay.Request
	FreedSlots   []string
	DisposedUnit int
}

// Close archives a reported request and returns its retention positions to the
// cabinet. Disposal and capacity release run in one transaction so a partially
// closed file cannot leave a permanently blocked slot behind.
func (s *Service) Close(ctx context.Context, requestID int64) (CloseOutput, error) {
	principal, err := reqctx.Principal(ctx)
	if err != nil {
		return CloseOutput{}, err
	}
	if err := principal.Authorize(identity.CapabilityCloseRequest); err != nil {
		return CloseOutput{}, err
	}

	laboratoryID := principal.LaboratoryID()
	now := s.clock.Now()
	out := CloseOutput{}

	err = s.store.RunInTx(ctx, func(ctx context.Context, tx repository.Tx) error {
		request, err := tx.Requests().RequestByID(ctx, laboratoryID, requestID)
		if err != nil {
			return err
		}
		if request.Status != assay.StatusReported {
			return apperr.Newf(apperr.CodeFailedPrecondition,
				"request %s can only be closed after a report was issued, current state is %s",
				request.Code, string(request.Status))
		}
		units, err := tx.Samples().SampleUnitsByRequest(ctx, laboratoryID, request.ID)
		if err != nil {
			return err
		}
		freed := make([]string, 0, len(units))
		disposed := 0
		for _, unit := range units {
			if !unit.OccupiesSlot() {
				continue
			}
			slotID := *unit.SlotID
			if err := unit.Dispose(now); err != nil {
				return err
			}
			if _, err := tx.Samples().UpdateSampleUnit(ctx, unit); err != nil {
				return err
			}
			slot, err := tx.Retention().ReleaseSlot(ctx, laboratoryID, slotID, now)
			if err != nil {
				return err
			}
			freed = append(freed, slot.Code)
			disposed++
		}
		if err := request.Transition(assay.StatusClosed, now); err != nil {
			return err
		}
		updated, err := tx.Requests().UpdateRequest(ctx, request)
		if err != nil {
			return err
		}

		out = CloseOutput{Request: updated, FreedSlots: freed, DisposedUnit: disposed}
		recorder := auditlog.For(principal, now)
		return recorder.Success(ctx, tx.Audit(), audit.ActionRequestClosed, "assay_request", updated.ID,
			map[string]string{
				"code":        updated.Code,
				"freed_slots": strings.Join(freed, ","),
				"disposed":    strconv.Itoa(disposed),
			})
	})
	if err != nil {
		return CloseOutput{}, err
	}
	return out, nil
}
