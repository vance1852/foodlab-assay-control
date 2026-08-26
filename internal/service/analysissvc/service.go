// Package analysissvc implements the measurement chain: schedule an assay on an
// instrument, record the measurement, review it and adjudicate retest orders.
package analysissvc

import (
	"context"
	"encoding/json"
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
	"github.com/vance1852/foodlab-assay-control/internal/domain/notify"
	"github.com/vance1852/foodlab-assay-control/internal/repository"
	"github.com/vance1852/foodlab-assay-control/internal/reqctx"
)

// Service owns the measurement use cases.
type Service struct {
	store       repository.Store
	clock       clock.Clock
	maxAttempts int
}

// New builds the measurement service.
func New(store repository.Store, clk clock.Clock, notificationMaxAttempts int) *Service {
	if notificationMaxAttempts < 1 {
		notificationMaxAttempts = 3
	}
	return &Service{store: store, clock: clk, maxAttempts: notificationMaxAttempts}
}

// ScheduleInput describes one assay to schedule.
type ScheduleInput struct {
	RequestID      int64
	SampleUnitID   int64
	MethodCode     string
	InstrumentCode string
}

// ScheduleOutput reports the scheduled assay and the resources it now holds.
type ScheduleOutput struct {
	Assignment analysis.Assignment
	Instrument analysis.Instrument
	Request    assay.Request
}

// Schedule reserves an instrument for one sample unit and method. The instrument
// is claimed with a conditional update after the assignment row exists, so the
// exclusive binding and the assignment can never disagree.
func (s *Service) Schedule(ctx context.Context, in ScheduleInput) (ScheduleOutput, error) {
	principal, err := reqctx.Principal(ctx)
	if err != nil {
		return ScheduleOutput{}, err
	}
	if err := principal.Authorize(identity.CapabilityScheduleAssay); err != nil {
		return ScheduleOutput{}, err
	}
	out := ScheduleOutput{}
	err = s.store.RunInTx(ctx, func(ctx context.Context, tx repository.Tx) error {
		scheduled, err := s.scheduleWithin(ctx, tx, principal, in)
		if err != nil {
			return err
		}
		out = scheduled
		return nil
	})
	if err != nil {
		return ScheduleOutput{}, err
	}
	return out, nil
}

// scheduleWithin performs the scheduling inside an existing transaction so both
// the single and the batch entry point share one implementation.
func (s *Service) scheduleWithin(
	ctx context.Context,
	tx repository.Tx,
	principal identity.Principal,
	in ScheduleInput,
) (ScheduleOutput, error) {
	if in.RequestID <= 0 || in.SampleUnitID <= 0 {
		return ScheduleOutput{}, apperr.New(apperr.CodeInvalidArgument,
			"request and sample unit identifiers are required")
	}
	methodCode := strings.TrimSpace(in.MethodCode)
	instrumentCode := strings.TrimSpace(in.InstrumentCode)
	if methodCode == "" || instrumentCode == "" {
		return ScheduleOutput{}, apperr.New(apperr.CodeInvalidArgument,
			"method code and instrument code are required")
	}

	laboratoryID := principal.LaboratoryID()
	now := s.clock.Now()

	request, err := tx.Requests().RequestByID(ctx, laboratoryID, in.RequestID)
	if err != nil {
		return ScheduleOutput{}, scheduleLookupError("inspection request", err)
	}
	if !request.AcceptsAssignments() {
		return ScheduleOutput{}, apperr.Newf(apperr.CodeFailedPrecondition,
			"request %s does not accept assays in state %s", request.Code, string(request.Status))
	}
	unit, err := tx.Samples().SampleUnitByID(ctx, laboratoryID, in.SampleUnitID)
	if err != nil {
		return ScheduleOutput{}, scheduleLookupError("sample unit", err)
	}
	if unit.RequestID != request.ID {
		return ScheduleOutput{}, apperr.Newf(apperr.CodeFailedPrecondition,
			"sample unit %s does not belong to request %s", unit.Code, request.Code)
	}
	method, err := tx.Analysis().MethodByCode(ctx, methodCode)
	if err != nil {
		return ScheduleOutput{}, scheduleLookupError("test method "+methodCode, err)
	}
	if !method.Active {
		return ScheduleOutput{}, apperr.Newf(apperr.CodeFailedPrecondition,
			"method %s is withdrawn from the accredited scope", method.Code)
	}
	if !strings.EqualFold(method.Matrix, request.FoodCategory) {
		return ScheduleOutput{}, apperr.Newf(apperr.CodeFailedPrecondition,
			"method %s covers matrix %s, but request %s carries %s",
			method.Code, method.Matrix, request.Code, request.FoodCategory)
	}
	instrument, err := tx.Analysis().InstrumentByCode(ctx, laboratoryID, instrumentCode)
	if err != nil {
		return ScheduleOutput{}, scheduleLookupError("instrument "+instrumentCode, err)
	}
	if err := instrument.EnsureAssignable(now); err != nil {
		return ScheduleOutput{}, err
	}

	allowance := request.DueAt.Sub(now)
	if allowance <= 0 {
		return ScheduleOutput{}, apperr.Newf(apperr.CodeFailedPrecondition,
			"request %s passed its turnaround deadline and must be re-negotiated", request.Code)
	}
	assignment := analysis.Assignment{
		LaboratoryID: laboratoryID,
		RequestID:    request.ID,
		SampleUnitID: unit.ID,
		MethodID:     method.ID,
		AnalystID:    principal.User.ID,
		InstrumentID: instrument.ID,
		Status:       analysis.AssignmentScheduled,
		Attempt:      1,
		Version:      1,
		ScheduledAt:  now,
		DueAt:        method.Deadline(now, allowance),
		UpdatedAt:    now,
	}
	stored, err := tx.Analysis().CreateAssignment(ctx, assignment)
	if err != nil {
		return ScheduleOutput{}, err
	}
	occupied, err := tx.Analysis().OccupyInstrument(ctx, laboratoryID, instrument.ID, stored.ID, instrument.Version, now)
	if err != nil {
		return ScheduleOutput{}, err
	}
	// A unit can carry several assays at once, for example a metal scan and a
	// microbiology count on two aliquots. Custody moves to the analyst on the first
	// assay and stays there until the last one is measured.
	if unit.Status != assay.SampleInTest {
		if err := unit.CheckOut(now); err != nil {
			return ScheduleOutput{}, err
		}
		if _, err := tx.Samples().UpdateSampleUnit(ctx, unit); err != nil {
			return ScheduleOutput{}, err
		}
	}
	if request.Status == assay.StatusAccepted {
		if err := request.Transition(assay.StatusTesting, now); err != nil {
			return ScheduleOutput{}, err
		}
		request, err = tx.Requests().UpdateRequest(ctx, request)
		if err != nil {
			return ScheduleOutput{}, err
		}
	}

	recorder := auditlog.For(principal, now)
	err = recorder.Success(ctx, tx.Audit(), audit.ActionAssignmentCreated, "test_assignment", stored.ID,
		map[string]string{
			"request":    request.Code,
			"sample":     unit.Code,
			"method":     method.Code,
			"instrument": occupied.Code,
			"due_at":     clock.Format(stored.DueAt),
		})
	if err != nil {
		return ScheduleOutput{}, err
	}
	return ScheduleOutput{Assignment: stored, Instrument: occupied, Request: request}, nil
}

// RecordInput describes a measurement handed in by an analyst.
type RecordInput struct {
	AssignmentID  int64
	MeasuredValue float64
	Unit          string
	ControlPassed bool
	Remark        string
}

// RecordOutput reports the stored measurement and any retest it triggered.
type RecordOutput struct {
	Assignment analysis.Assignment
	Result     analysis.Result
	Retest     *analysis.RetestOrder
}

// Record stores a measurement, releases the instrument and opens a retest order
// when the finding is out of limit or the quality control failed. The retest and
// its notification job are written in the same transaction as the result, so an
// out-of-limit finding can never be persisted without its follow-up.
func (s *Service) Record(ctx context.Context, in RecordInput) (RecordOutput, error) {
	principal, err := reqctx.Principal(ctx)
	if err != nil {
		return RecordOutput{}, err
	}
	if err := principal.Authorize(identity.CapabilityRecordResult); err != nil {
		return RecordOutput{}, err
	}
	if in.AssignmentID <= 0 {
		return RecordOutput{}, apperr.New(apperr.CodeInvalidArgument, "assignment identifier is required")
	}

	laboratoryID := principal.LaboratoryID()
	now := s.clock.Now()
	out := RecordOutput{}

	err = s.store.RunInTx(ctx, func(ctx context.Context, tx repository.Tx) error {
		assignment, err := tx.Analysis().AssignmentByID(ctx, laboratoryID, in.AssignmentID)
		if err != nil {
			return err
		}
		if assignment.Status.Settled() {
			return apperr.Newf(apperr.CodeFailedPrecondition,
				"assignment %d is already %s", assignment.ID, string(assignment.Status))
		}
		method, err := tx.Analysis().MethodByID(ctx, assignment.MethodID)
		if err != nil {
			return err
		}
		verdict, err := method.Judge(in.MeasuredValue, in.Unit)
		if err != nil {
			return err
		}
		if !in.ControlPassed {
			verdict = analysis.VerdictInconclusive
		}

		if assignment.Status == analysis.AssignmentScheduled {
			if err := assignment.Start(now); err != nil {
				return err
			}
			assignment, err = tx.Analysis().UpdateAssignment(ctx, assignment)
			if err != nil {
				return err
			}
		}
		if err := assignment.Measure(now); err != nil {
			return err
		}
		assignment, err = tx.Analysis().UpdateAssignment(ctx, assignment)
		if err != nil {
			return err
		}

		result := analysis.Result{
			AssignmentID:  assignment.ID,
			Attempt:       assignment.Attempt,
			MeasuredValue: in.MeasuredValue,
			Unit:          strings.TrimSpace(in.Unit),
			Verdict:       verdict,
			ControlPassed: in.ControlPassed,
			Remark:        strings.TrimSpace(in.Remark),
			RecordedBy:    principal.User.ID,
			RecordedAt:    now,
		}
		storedResult, err := tx.Analysis().CreateResult(ctx, result)
		if err != nil {
			return err
		}
		if _, err := tx.Analysis().ReleaseInstrument(ctx, laboratoryID, assignment.InstrumentID, assignment.ID, now); err != nil {
			return err
		}
		// The unit only returns to its retention slot once no other assay still
		// holds it, otherwise a parallel measurement would lose its material.
		pending, err := s.unitHasPendingWork(ctx, tx, laboratoryID, assignment)
		if err != nil {
			return err
		}
		if !pending {
			unit, err := tx.Samples().SampleUnitByID(ctx, laboratoryID, assignment.SampleUnitID)
			if err != nil {
				return err
			}
			if err := unit.CheckIn(now); err != nil {
				return err
			}
			if _, err := tx.Samples().UpdateSampleUnit(ctx, unit); err != nil {
				return err
			}
		}

		out = RecordOutput{Assignment: assignment, Result: storedResult}
		recorder := auditlog.For(principal, now)
		err = recorder.Success(ctx, tx.Audit(), audit.ActionResultRecorded, "assay_result", storedResult.ID,
			map[string]string{
				"assignment": strconv.FormatInt(assignment.ID, 10),
				"method":     method.Code,
				"verdict":    string(storedResult.Verdict),
				"value":      strconv.FormatFloat(storedResult.MeasuredValue, 'f', -1, 64),
			})
		if err != nil {
			return err
		}
		if !storedResult.RequiresRetest() {
			return nil
		}

		request, err := tx.Requests().RequestByID(ctx, laboratoryID, assignment.RequestID)
		if err != nil {
			return err
		}
		order := analysis.RetestOrder{
			LaboratoryID: laboratoryID,
			RequestID:    assignment.RequestID,
			AssignmentID: assignment.ID,
			Reason:       retestReason(storedResult, method),
			Status:       analysis.RetestOpen,
			OpenedBy:     principal.User.ID,
			OpenedAt:     now,
		}
		storedOrder, err := tx.Analysis().CreateRetestOrder(ctx, order)
		if err != nil {
			return err
		}
		out.Retest = &storedOrder
		payload, err := json.Marshal(map[string]string{
			"request":    request.Code,
			"assignment": strconv.FormatInt(assignment.ID, 10),
			"reason":     storedOrder.Reason,
		})
		if err != nil {
			return apperr.Wrap(apperr.CodeInternal, "retest notification payload is not serialisable", err)
		}
		if _, err := tx.Notifications().Enqueue(ctx, notify.Job{
			LaboratoryID: laboratoryID,
			Kind:         notify.KindRetestOpened,
			Payload:      string(payload),
			Status:       notify.JobPending,
			MaxAttempts:  s.maxAttempts,
			NextRunAt:    now,
			CreatedAt:    now,
			UpdatedAt:    now,
		}); err != nil {
			return err
		}
		return recorder.Success(ctx, tx.Audit(), audit.ActionRetestOpened, "retest_order", storedOrder.ID,
			map[string]string{
				"request": request.Code,
				"reason":  storedOrder.Reason,
			})
	})
	if err != nil {
		return RecordOutput{}, err
	}
	return out, nil
}

// unitHasPendingWork reports whether another assay of the same sample unit is
// still scheduled, running or awaiting review.
func (s *Service) unitHasPendingWork(
	ctx context.Context,
	tx repository.Tx,
	laboratoryID int64,
	current analysis.Assignment,
) (bool, error) {
	assignments, err := tx.Analysis().AssignmentsByRequest(ctx, laboratoryID, current.RequestID)
	if err != nil {
		return false, err
	}
	for _, candidate := range assignments {
		if candidate.ID == current.ID || candidate.SampleUnitID != current.SampleUnitID {
			continue
		}
		if !candidate.Status.Settled() {
			return true, nil
		}
	}
	return false, nil
}

// scheduleLookupError reports a failed scheduling reference in the vocabulary of
// the scheduling workflow. A reference that resolves to no row keeps its
// not-found classification so a mistyped method or instrument code surfaces as
// 404 instead of being mistaken for a sample-state business error (422), which
// would route the failure back to intake as a status problem. Other dependency
// failures are still reported as a precondition the caller can act on.
func scheduleLookupError(subject string, err error) error {
	if err == nil {
		return nil
	}
	switch code := apperr.CodeOf(err); code {
	case apperr.CodeCanceled, apperr.CodeDeadlineExceeded:
		return err
	case apperr.CodeNotFound:
		return apperr.Wrapf(apperr.CodeNotFound, err, "%s was not found", subject)
	default:
		return apperr.Demote(
			apperr.CodeFailedPrecondition,
			fmt.Sprintf("%s is not available for scheduling", subject),
			err,
		)
	}
}

func retestReason(result analysis.Result, method analysis.Method) string {
	switch {
	case !result.ControlPassed:
		return fmt.Sprintf("quality control failed for method %s", method.Code)
	case result.Verdict == analysis.VerdictFail:
		return fmt.Sprintf("%s measured %.4g %s above the limit of %.4g %s",
			method.Analyte, result.MeasuredValue, result.Unit, method.LimitValue, method.Unit)
	default:
		return fmt.Sprintf("method %s produced an inconclusive result", method.Code)
	}
}

// ReviewInput describes a quality review decision.
type ReviewInput struct {
	AssignmentID int64
	Accept       bool
	Note         string
}

// ReviewOutput reports the reviewed assignment and the request state after it.
type ReviewOutput struct {
	Assignment analysis.Assignment
	Result     analysis.Result
	Request    assay.Request
}

// Review accepts or rejects a measurement. Accepting the last outstanding assay
// moves the request into the reviewed state; rejecting one sends the sample unit
// back onto the instrument for another attempt.
func (s *Service) Review(ctx context.Context, in ReviewInput) (ReviewOutput, error) {
	principal, err := reqctx.Principal(ctx)
	if err != nil {
		return ReviewOutput{}, err
	}
	if err := principal.Authorize(identity.CapabilityReviewResult); err != nil {
		return ReviewOutput{}, err
	}
	if in.AssignmentID <= 0 {
		return ReviewOutput{}, apperr.New(apperr.CodeInvalidArgument, "assignment identifier is required")
	}
	if strings.TrimSpace(in.Note) == "" {
		return ReviewOutput{}, apperr.New(apperr.CodeInvalidArgument, "a review note is required")
	}

	laboratoryID := principal.LaboratoryID()
	now := s.clock.Now()
	out := ReviewOutput{}

	err = s.store.RunInTx(ctx, func(ctx context.Context, tx repository.Tx) error {
		assignment, err := tx.Analysis().AssignmentByID(ctx, laboratoryID, in.AssignmentID)
		if err != nil {
			return err
		}
		if assignment.Status != analysis.AssignmentMeasured {
			return apperr.Newf(apperr.CodeFailedPrecondition,
				"assignment %d must carry a measurement before review, current state is %s",
				assignment.ID, string(assignment.Status))
		}
		result, err := tx.Analysis().LatestResultByAssignment(ctx, assignment.ID)
		if err != nil {
			return err
		}
		request, err := tx.Requests().RequestByID(ctx, laboratoryID, assignment.RequestID)
		if err != nil {
			return err
		}
		recorder := auditlog.For(principal, now)

		if !in.Accept {
			if err := assignment.Repeat(now); err != nil {
				return err
			}
			assignment, err = tx.Analysis().UpdateAssignment(ctx, assignment)
			if err != nil {
				return err
			}
			instrument, err := tx.Analysis().InstrumentByID(ctx, laboratoryID, assignment.InstrumentID)
			if err != nil {
				return err
			}
			if _, err := tx.Analysis().OccupyInstrument(ctx, laboratoryID, instrument.ID, assignment.ID, instrument.Version, now); err != nil {
				return err
			}
			unit, err := tx.Samples().SampleUnitByID(ctx, laboratoryID, assignment.SampleUnitID)
			if err != nil {
				return err
			}
			if unit.Status != assay.SampleInTest {
				if err := unit.CheckOut(now); err != nil {
					return err
				}
				if _, err := tx.Samples().UpdateSampleUnit(ctx, unit); err != nil {
					return err
				}
			}
			out = ReviewOutput{Assignment: assignment, Result: result, Request: request}
			return recorder.Append(ctx, tx.Audit(), auditlog.Entry{
				Action:     audit.ActionResultReviewed,
				ObjectType: "assay_result",
				ObjectID:   strconv.FormatInt(result.ID, 10),
				Outcome:    audit.OutcomeRejected,
				Detail: map[string]string{
					"assignment": strconv.FormatInt(assignment.ID, 10),
					"attempt":    strconv.Itoa(assignment.Attempt),
					"note":       strings.TrimSpace(in.Note),
				},
			})
		}

		if err := result.Accept(principal.User.ID, in.Note, now); err != nil {
			return err
		}
		result, err = tx.Analysis().UpdateResult(ctx, result)
		if err != nil {
			return err
		}
		if err := assignment.Review(now); err != nil {
			return err
		}
		assignment, err = tx.Analysis().UpdateAssignment(ctx, assignment)
		if err != nil {
			return err
		}

		assignments, err := tx.Analysis().AssignmentsByRequest(ctx, laboratoryID, request.ID)
		if err != nil {
			return err
		}
		allSettled := true
		for _, candidate := range assignments {
			if !candidate.Status.Settled() {
				allSettled = false
				break
			}
		}
		if allSettled && request.Status == assay.StatusTesting {
			if err := request.Transition(assay.StatusReviewed, now); err != nil {
				return err
			}
			request, err = tx.Requests().UpdateRequest(ctx, request)
			if err != nil {
				return err
			}
		}

		out = ReviewOutput{Assignment: assignment, Result: result, Request: request}
		return recorder.Success(ctx, tx.Audit(), audit.ActionResultReviewed, "assay_result", result.ID,
			map[string]string{
				"assignment": strconv.FormatInt(assignment.ID, 10),
				"verdict":    string(result.Verdict),
				"note":       strings.TrimSpace(in.Note),
			})
	})
	if err != nil {
		return ReviewOutput{}, err
	}
	return out, nil
}

// ResolveRetestInput describes the adjudication of a retest order.
type ResolveRetestInput struct {
	RequestID     int64
	RetestOrderID int64
	Resolved      bool
	Resolution    string
}

// ResolveRetest closes an open retest order with a documented decision.
func (s *Service) ResolveRetest(ctx context.Context, in ResolveRetestInput) (analysis.RetestOrder, error) {
	principal, err := reqctx.Principal(ctx)
	if err != nil {
		return analysis.RetestOrder{}, err
	}
	if err := principal.Authorize(identity.CapabilityResolveRetest); err != nil {
		return analysis.RetestOrder{}, err
	}

	laboratoryID := principal.LaboratoryID()
	now := s.clock.Now()
	resolved := analysis.RetestOrder{}

	err = s.store.RunInTx(ctx, func(ctx context.Context, tx repository.Tx) error {
		orders, err := tx.Analysis().RetestOrdersByRequest(ctx, laboratoryID, in.RequestID)
		if err != nil {
			return err
		}
		var target analysis.RetestOrder
		found := false
		for _, order := range orders {
			if order.ID == in.RetestOrderID {
				target = order
				found = true
				break
			}
		}
		if !found {
			return apperr.Newf(apperr.CodeNotFound,
				"retest order %d was not found on this request", in.RetestOrderID)
		}
		status := analysis.RetestRejected
		if in.Resolved {
			status = analysis.RetestResolved
		}
		if err := target.Resolve(status, principal.User.ID, in.Resolution, now); err != nil {
			return err
		}
		stored, err := tx.Analysis().UpdateRetestOrder(ctx, target)
		if err != nil {
			return err
		}
		resolved = stored
		recorder := auditlog.For(principal, now)
		return recorder.Success(ctx, tx.Audit(), audit.ActionRetestResolved, "retest_order", stored.ID,
			map[string]string{
				"status":     string(stored.Status),
				"resolution": stored.Resolution,
			})
	})
	if err != nil {
		return analysis.RetestOrder{}, err
	}
	return resolved, nil
}

// ListInstruments returns the instrument fleet with calibration state.
func (s *Service) ListInstruments(ctx context.Context) ([]analysis.Instrument, error) {
	principal, err := reqctx.Principal(ctx)
	if err != nil {
		return nil, err
	}
	if err := principal.Authorize(identity.CapabilityViewInstruments); err != nil {
		return nil, err
	}
	return s.store.Analysis().ListInstruments(ctx, principal.LaboratoryID())
}

// OverdueAssignments reports unsettled assays that passed their deadline. The
// background sweeper uses it, so the deadline rule stays in one place.
func (s *Service) OverdueAssignments(ctx context.Context, laboratoryID int64, requestID int64, now time.Time) ([]analysis.Assignment, error) {
	assignments, err := s.store.Analysis().AssignmentsByRequest(ctx, laboratoryID, requestID)
	if err != nil {
		return nil, err
	}
	overdue := make([]analysis.Assignment, 0, len(assignments))
	for _, assignment := range assignments {
		if assignment.Overdue(now) {
			overdue = append(overdue, assignment)
		}
	}
	return overdue, nil
}
