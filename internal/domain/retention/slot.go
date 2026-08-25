// Package retention models the legally mandated retention cabinet: every stored
// sample unit occupies one position in a temperature controlled slot. Capacity is
// a hard business invariant, so the domain refuses to over allocate and the SQL
// layer repeats the guard as a conditional update.
package retention

import (
	"strings"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
)

// SlotStatus is the operational state of a retention slot.
type SlotStatus string

const (
	// SlotAvailable means the slot accepts new sample units.
	SlotAvailable SlotStatus = "available"
	// SlotFull means every position is occupied.
	SlotFull SlotStatus = "full"
	// SlotMaintenance means the slot is out of service.
	SlotMaintenance SlotStatus = "maintenance"
)

// Slot is one addressable retention position group.
type Slot struct {
	ID            int64
	LaboratoryID  int64
	Code          string
	Zone          string
	TemperatureC  int
	Capacity      int
	UsedCount     int
	Status        SlotStatus
	Version       int64
	UpdatedAt     time.Time
	LastReleaseAt *time.Time
}

// Validate rejects slots that cannot be persisted.
func (s Slot) Validate() error {
	if s.LaboratoryID <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "retention slot must belong to a laboratory")
	}
	if strings.TrimSpace(s.Code) == "" {
		return apperr.New(apperr.CodeInvalidArgument, "retention slot code must not be empty")
	}
	if s.Capacity <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, "retention slot capacity must be positive")
	}
	if s.UsedCount < 0 {
		return apperr.New(apperr.CodeInvalidArgument, "retention slot usage must not be negative")
	}
	if s.UsedCount > s.Capacity {
		return apperr.Newf(apperr.CodeConflict,
			"retention slot %s reports %d occupied positions for a capacity of %d", s.Code, s.UsedCount, s.Capacity)
	}
	switch s.Status {
	case SlotAvailable, SlotFull, SlotMaintenance:
	default:
		return apperr.Newf(apperr.CodeInvalidArgument, "retention slot status %q is not recognised", string(s.Status))
	}
	if s.TemperatureC < -30 || s.TemperatureC > 25 {
		return apperr.New(apperr.CodeInvalidArgument, "retention temperature must stay between -30C and 25C")
	}
	return nil
}

// Free reports the number of remaining positions.
func (s Slot) Free() int {
	free := s.Capacity - s.UsedCount
	if free < 0 {
		return 0
	}
	return free
}

// Accepts reports whether the slot can take another unit right now.
func (s Slot) Accepts() bool {
	return s.Status == SlotAvailable && s.Free() > 0
}

// Reserve claims one position. The returned error distinguishes an exhausted
// cabinet from a slot that is administratively unavailable, because the two
// cases lead to different operator actions.
func (s *Slot) Reserve(at time.Time) error {
	if s.Status == SlotMaintenance {
		return apperr.Newf(apperr.CodeFailedPrecondition, "retention slot %s is under maintenance", s.Code)
	}
	if s.Free() <= 0 {
		return apperr.Newf(apperr.CodeExhausted,
			"retention slot %s has no free position (capacity %d)", s.Code, s.Capacity)
	}
	s.UsedCount++
	if s.UsedCount >= s.Capacity {
		s.Status = SlotFull
	}
	s.UpdatedAt = at
	return nil
}

// Release frees one position after disposal.
func (s *Slot) Release(at time.Time) error {
	if s.UsedCount <= 0 {
		return apperr.Newf(apperr.CodeFailedPrecondition,
			"retention slot %s has no occupied position to release", s.Code)
	}
	s.UsedCount--
	if s.Status == SlotFull && s.UsedCount < s.Capacity {
		s.Status = SlotAvailable
	}
	released := at
	s.LastReleaseAt = &released
	s.UpdatedAt = at
	return nil
}

// ReleasePlan tallies the retention positions a closing request hands back to
// the cabinet. A request may keep several sample units in the same slot, and each
// unit reserved one position at intake, so disposal must release one position per
// unit rather than one per slot. The plan counts the pending releases per slot so
// the caller can drive the capacity update once for every occupied position while
// still reporting each touched slot a single time.
type ReleasePlan struct {
	order   []int64
	counts  map[int64]int
	created map[int64]bool
}

// NewReleasePlan builds an empty plan.
func NewReleasePlan() *ReleasePlan {
	return &ReleasePlan{counts: map[int64]int{}, created: map[int64]bool{}}
}

// Add registers one position of the slot for release and reports whether this is
// the first position handed back for that slot, so the caller records the slot
// code exactly once even when several units shared it.
func (p *ReleasePlan) Add(slotID int64) bool {
	if slotID <= 0 {
		return false
	}
	p.counts[slotID]++
	first := !p.created[slotID]
	if first {
		p.created[slotID] = true
		p.order = append(p.order, slotID)
	}
	return first
}

// Releases reports how many positions the plan must hand back for a slot.
func (p *ReleasePlan) Releases(slotID int64) int {
	return p.counts[slotID]
}

// SlotIDs returns the slots the plan addresses, in the order their first unit was
// disposed.
func (p *ReleasePlan) SlotIDs() []int64 {
	return append([]int64(nil), p.order...)
}

// Size reports how many slots the plan addresses.
func (p *ReleasePlan) Size() int {
	return len(p.order)
}

// TemperatureFits reports whether the slot may host a food category. Chilled
// categories must not be stored in an ambient cabinet.
func (s Slot) TemperatureFits(category string) bool {
	switch strings.ToLower(strings.TrimSpace(category)) {
	case "frozen_food", "ice_cream":
		return s.TemperatureC <= -15
	case "dairy", "fresh_meat", "aquatic_product", "chilled_deli":
		return s.TemperatureC <= 8
	default:
		return true
	}
}
