// Package clock centralises time access. The laboratory reports legal turnaround
// deadlines in the China Standard Time business zone, so every timestamp is
// normalised to a fixed +08:00 offset instead of the host locale. Tests inject a
// deterministic clock to exercise deadline boundaries without sleeping.
package clock

import (
	"sync"
	"time"
)

// BusinessZoneName is the label used in persisted and rendered timestamps.
const BusinessZoneName = "CST"

// businessZone is a fixed offset zone so containers do not need tzdata.
var businessZone = time.FixedZone(BusinessZoneName, 8*60*60)

// Zone returns the business location used for all deadline arithmetic.
func Zone() *time.Location {
	return businessZone
}

// Clock abstracts the current time.
type Clock interface {
	Now() time.Time
}

type systemClock struct{}

// System returns a clock backed by the host time, normalised to the business zone.
func System() Clock {
	return systemClock{}
}

func (systemClock) Now() time.Time {
	return time.Now().In(businessZone)
}

// Fixed is a deterministic clock used by tests and by the migration guard when a
// reproducible timestamp is required.
type Fixed struct {
	mu  sync.Mutex
	now time.Time
}

// NewFixed builds a deterministic clock anchored at the given instant.
func NewFixed(at time.Time) *Fixed {
	return &Fixed{now: at.In(businessZone)}
}

// Now returns the current deterministic instant.
func (f *Fixed) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

// Advance moves the deterministic clock forward.
func (f *Fixed) Advance(d time.Duration) time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
	return f.now
}

// Set overrides the deterministic instant.
func (f *Fixed) Set(at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = at.In(businessZone)
}

// Truncate normalises a timestamp to whole seconds in the business zone. SQLite
// stores RFC3339 strings, so persisted and in-memory values must agree on
// precision to keep comparisons stable.
func Truncate(t time.Time) time.Time {
	return t.In(businessZone).Truncate(time.Second)
}

// Format renders a timestamp in the canonical persisted layout.
func Format(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return Truncate(t).Format(time.RFC3339)
}

// Parse reads a canonical persisted timestamp.
func Parse(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, err
	}
	return parsed.In(businessZone), nil
}
