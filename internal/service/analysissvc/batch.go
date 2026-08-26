package analysissvc

import (
	"context"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/domain/identity"
	"github.com/vance1852/foodlab-assay-control/internal/repository"
	"github.com/vance1852/foodlab-assay-control/internal/reqctx"
)

// BatchItem is the outcome of one entry of a batch schedule request.
type BatchItem struct {
	Index        int
	Scheduled    bool
	AssignmentID int64
	Instrument   string
	ErrorCode    apperr.Code
	ErrorMessage string
}

// BatchOutput aggregates the per item outcomes.
type BatchOutput struct {
	Items     []BatchItem
	Succeeded int
	Failed    int
}

// maxBatchSize keeps one request from occupying the instrument fleet for an
// unbounded amount of time.
const maxBatchSize = 20

// ScheduleBatch schedules several assays and reports each outcome separately.
// Every entry runs in its own transaction: a rejected entry must not roll back the
// assays that were already reserved, and a successful entry must not be undone by
// a later failure.
func (s *Service) ScheduleBatch(ctx context.Context, inputs []ScheduleInput) (BatchOutput, error) {
	principal, err := reqctx.Principal(ctx)
	if err != nil {
		return BatchOutput{}, err
	}
	if err := principal.Authorize(identity.CapabilityScheduleAssay); err != nil {
		return BatchOutput{}, err
	}
	if len(inputs) == 0 {
		return BatchOutput{}, apperr.New(apperr.CodeInvalidArgument, "batch must contain at least one entry")
	}
	if len(inputs) > maxBatchSize {
		return BatchOutput{}, apperr.Newf(apperr.CodeInvalidArgument,
			"batch may contain at most %d entries", maxBatchSize)
	}

	out := BatchOutput{Items: make([]BatchItem, 0, len(inputs))}
	for index, input := range inputs {
		if err := ctx.Err(); err != nil {
			// A cancelled caller stops the batch, but the entries that already
			// committed keep their result.
			return out, apperr.FromContextError(err)
		}
		item := BatchItem{Index: index}
		var scheduled ScheduleOutput
		err := s.store.RunInTx(ctx, func(ctx context.Context, tx repository.Tx) error {
			result, err := s.scheduleWithin(ctx, tx, principal, input)
			if err != nil {
				return err
			}
			scheduled = result
			return nil
		})
		if err != nil {
			classified := apperr.Classify(err)
			if classified.Code() == apperr.CodeCanceled || classified.Code() == apperr.CodeDeadlineExceeded {
				return out, classified
			}
			item.ErrorCode = classified.Code()
			item.ErrorMessage = classified.Message()
			out.Failed++
			out.Items = append(out.Items, item)
			continue
		}
		item.Scheduled = true
		item.AssignmentID = scheduled.Assignment.ID
		item.Instrument = scheduled.Instrument.Code
		out.Succeeded++
		out.Items = append(out.Items, item)
	}
	return out, nil
}
