// Package assay models the inspection request lifecycle: a client submits food
// products for testing, the laboratory registers sample units, runs assays and
// finally issues a disposition. The status machine here is the authority for
// every transition; services must not write statuses directly.
package assay

import (
	"strings"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
)

// RequestStatus is the lifecycle state of an inspection request.
type RequestStatus string

const (
	// StatusDraft means the request exists but has not been accepted yet.
	StatusDraft RequestStatus = "draft"
	// StatusAccepted means sample units are registered and stored.
	StatusAccepted RequestStatus = "accepted"
	// StatusTesting means at least one assignment is scheduled.
	StatusTesting RequestStatus = "testing"
	// StatusReviewed means every assignment carries a reviewed result.
	StatusReviewed RequestStatus = "reviewed"
	// StatusReported means the disposition and report number were issued.
	StatusReported RequestStatus = "reported"
	// StatusClosed means retention slots were released and the file is archived.
	StatusClosed RequestStatus = "closed"
	// StatusCancelled is the terminal branch for withdrawn requests.
	StatusCancelled RequestStatus = "cancelled"
)

var requestTransitions = map[RequestStatus][]RequestStatus{
	StatusDraft:     {StatusAccepted, StatusCancelled},
	StatusAccepted:  {StatusTesting, StatusCancelled},
	StatusTesting:   {StatusReviewed, StatusCancelled},
	StatusReviewed:  {StatusReported},
	StatusReported:  {StatusClosed},
	StatusClosed:    {},
	StatusCancelled: {},
}

// Priority influences the turnaround deadline of scheduled assignments.
type Priority string

const (
	PriorityRoutine  Priority = "routine"
	PriorityExpedite Priority = "expedite"
	PriorityUrgent   Priority = "urgent"
)

var priorityHours = map[Priority]int{
	PriorityRoutine:  120,
	PriorityExpedite: 48,
	PriorityUrgent:   24,
}

// ParsePriority validates an external priority value.
func ParsePriority(value string) (Priority, error) {
	priority := Priority(strings.TrimSpace(strings.ToLower(value)))
	if _, ok := priorityHours[priority]; !ok {
		return "", apperr.Newf(apperr.CodeInvalidArgument, "priority %q is not recognised", value)
	}
	return priority, nil
}

// MaxTurnaround returns the contractual turnaround allowance of the priority.
func (p Priority) MaxTurnaround() time.Duration {
	hours, ok := priorityHours[p]
	if !ok {
		return time.Duration(priorityHours[PriorityRoutine]) * time.Hour
	}
	return time.Duration(hours) * time.Hour
}

// ParseRequestStatus validates an external status value.
func ParseRequestStatus(value string) (RequestStatus, error) {
	status := RequestStatus(strings.TrimSpace(strings.ToLower(value)))
	if _, ok := requestTransitions[status]; !ok {
		return "", apperr.Newf(apperr.CodeInvalidArgument, "request status %q is not recognised", value)
	}
	return status, nil
}

// Terminal reports whether no further transition is allowed.
func (s RequestStatus) Terminal() bool {
	return len(requestTransitions[s]) == 0
}

// CanTransitionTo reports whether the transition is part of the state machine.
func (s RequestStatus) CanTransitionTo(next RequestStatus) bool {
	for _, allowed := range requestTransitions[s] {
		if allowed == next {
			return true
		}
	}
	return false
}

// IntakeChannel records how the samples reached the laboratory. The channel is
// part of the chain of custody and was added by migration 002 for requests that
// arrive through a regulator transfer.
type IntakeChannel string

const (
	// ChannelWalkIn means the client delivered the samples in person.
	ChannelWalkIn IntakeChannel = "walk_in"
	// ChannelCourier means the samples arrived by cold chain courier.
	ChannelCourier IntakeChannel = "courier"
	// ChannelRegulatorTransfer means a supervising authority handed the samples over.
	ChannelRegulatorTransfer IntakeChannel = "regulator_transfer"
)

var intakeChannels = map[IntakeChannel]bool{
	ChannelWalkIn:            true,
	ChannelCourier:           true,
	ChannelRegulatorTransfer: true,
}

// ParseIntakeChannel validates an external channel value.
func ParseIntakeChannel(value string) (IntakeChannel, error) {
	channel := IntakeChannel(strings.TrimSpace(strings.ToLower(value)))
	if channel == "" {
		return ChannelWalkIn, nil
	}
	if !intakeChannels[channel] {
		return "", apperr.Newf(apperr.CodeInvalidArgument, "intake channel %q is not recognised", value)
	}
	return channel, nil
}

// Request is an inspection request submitted by a client.
type Request struct {
	ID            int64
	LaboratoryID  int64
	ClientID      int64
	Code          string
	ProductName   string
	FoodCategory  string
	BatchNo       string
	IntakeChannel IntakeChannel
	Priority      Priority
	Status        RequestStatus
	Version       int64
	ReceivedAt    time.Time
	DueAt         time.Time
	ReportNo      string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	ClosedAt      *time.Time
}

// Validate rejects requests that cannot be persisted.
func (r Request) Validate() error {
	if r.LaboratoryID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "request must belong to a laboratory")
	}
	if r.ClientID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "request must reference a client")
	}
	if strings.TrimSpace(r.ProductName) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "product name must not be empty")
	}
	if strings.TrimSpace(r.FoodCategory) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "food category must not be empty")
	}
	if _, ok := priorityHours[r.Priority]; !ok {
		return apperr.Newf(apperr.CodeInvalidArgument, "priority %q is not recognised", string(r.Priority))
	}
	if !intakeChannels[r.IntakeChannel] {
		return apperr.Newf(apperr.CodeInvalidArgument, "intake channel %q is not recognised", string(r.IntakeChannel))
	}
	if _, ok := requestTransitions[r.Status]; !ok {
		return apperr.Newf(apperr.CodeInvalidArgument, "request status %q is not recognised", string(r.Status))
	}
	if r.ReceivedAt.IsZero() {
		return apperr.New(apperr.CodeInvalidArgument, "received timestamp must be set")
	}
	if !r.DueAt.After(r.ReceivedAt) {
		return apperr.New(apperr.CodeInvalidArgument, "due timestamp must be after the received timestamp")
	}
	return nil
}

// Transition applies a state machine move, returning a precondition failure for
// any move outside the declared graph.
func (r *Request) Transition(next RequestStatus, at time.Time) error {
	if _, ok := requestTransitions[next]; !ok {
		return apperr.Newf(apperr.CodeInvalidArgument, "request status %q is not recognised", string(next))
	}
	if r.Status == next {
		return apperr.Newf(apperr.CodeFailedPrecondition, "request %s is already %s", r.Code, string(next))
	}
	if !r.Status.CanTransitionTo(next) {
		return apperr.Newf(apperr.CodeFailedPrecondition,
			"request %s cannot move from %s to %s", r.Code, string(r.Status), string(next))
	}
	r.Status = next
	r.UpdatedAt = at
	if next == StatusClosed {
		closed := at
		r.ClosedAt = &closed
	}
	return nil
}

// Overdue reports whether the contractual turnaround has elapsed without a
// report. The comparison is inclusive of the deadline instant.
func (r Request) Overdue(now time.Time) bool {
	switch r.Status {
	case StatusReported, StatusClosed, StatusCancelled:
		return false
	default:
		return !now.Before(r.DueAt)
	}
}

// AcceptsAssignments reports whether new assignments may be scheduled.
func (r Request) AcceptsAssignments() bool {
	return r.Status == StatusAccepted || r.Status == StatusTesting
}

// Client is the organisation that submitted the request.
type Client struct {
	ID           int64
	LaboratoryID int64
	Code         string
	Name         string
	ContactName  string
	ContactPhone string
	CreatedAt    time.Time
}

// Validate rejects clients that cannot be persisted.
func (c Client) Validate() error {
	if c.LaboratoryID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "client must belong to a laboratory")
	}
	if strings.TrimSpace(c.Name) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "client name must not be empty")
	}
	if strings.TrimSpace(c.Code) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "client code must not be empty")
	}
	return nil
}
