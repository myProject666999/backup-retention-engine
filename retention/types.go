package retention

import "time"

// KeepTag is the tag that marks a snapshot as protected. A snapshot carrying
// this tag is always retained, independently of every retention rule.
const KeepTag = "keep"

// WarnFutureSnapshot is the warning message recorded for a snapshot whose
// TakenAt is later than the plan time. Such a snapshot still takes part in
// sorting and in every retention rule.
const WarnFutureSnapshot = "snapshot taken-at is later than the plan time; included in the plan anyway"

// Snapshot is one backup snapshot.
type Snapshot struct {
	// ID uniquely identifies the snapshot. When two snapshots share the same
	// TakenAt, the larger ID (lexicographic byte order) counts as newer.
	ID string

	// Source is the backup source. Snapshots of different sources are planned
	// independently and never share retention slots. The empty string is a
	// valid, independent source.
	Source string

	// TakenAt is the point in time the snapshot was taken, stored as an
	// absolute instant. Calendar buckets (day, week, month, year) are derived
	// from this instant shifted by the configured fixed offset.
	TakenAt time.Time

	// Tags is the set of labels attached to the snapshot. A snapshot carrying
	// KeepTag is protected.
	Tags map[string]struct{}

	// LockUntil, when strictly after the current time, protects the snapshot
	// from deletion. The zero value means "no lock". A deadline equal to the
	// current time is considered expired.
	LockUntil time.Time
}

// HasTag reports whether the snapshot carries the given tag.
func (s Snapshot) HasTag(tag string) bool {
	_, ok := s.Tags[tag]
	return ok
}

// Policy is the grandfather-father-son retention policy. Every field is a
// number of retained slots:
//
//   - LastN:  the N newest snapshots;
//   - Days:   one newest snapshot per distinct local day, up to N days;
//   - Weeks:  one newest snapshot per distinct ISO (year, week) bucket;
//   - Months: one newest snapshot per distinct local month;
//   - Years:  one newest snapshot per distinct local year.
//
// A zero count disables the corresponding rule. The rules are independent and
// their retained sets are unioned; a snapshot may be retained for several
// reasons at once.
type Policy struct {
	LastN  int
	Days   int
	Weeks  int
	Months int
	Years  int
}

// Validate checks the policy. Negative counts yield ErrInvalidPolicy; an
// all-zero policy yields ErrEmptyPolicy.
func (p Policy) Validate() error {
	if p.LastN < 0 || p.Days < 0 || p.Weeks < 0 || p.Months < 0 || p.Years < 0 {
		return ErrInvalidPolicy
	}
	if p.LastN == 0 && p.Days == 0 && p.Weeks == 0 && p.Months == 0 && p.Years == 0 {
		return ErrEmptyPolicy
	}
	return nil
}

// Config carries the planning configuration.
type Config struct {
	// Offset is the fixed offset east of UTC used to turn each snapshot
	// instant into local wall-clock time for day/week/month/year bucketing,
	// for example 8*time.Hour for UTC+8. It never uses the system time zone
	// database.
	Offset time.Duration
}

// Reason is a stable machine-readable code explaining why a snapshot is kept.
type Reason string

const (
	// ReasonProtectedKeep: the snapshot carries the keep tag.
	ReasonProtectedKeep Reason = "protected:keep"
	// ReasonProtectedLock: the plan time is strictly before the lock deadline.
	ReasonProtectedLock Reason = "protected:lock"
	// ReasonLastN: the snapshot is among the LastN newest unprotected snapshots.
	ReasonLastN Reason = "last-n"
	// ReasonDaily: the snapshot is the newest one in its local-day bucket.
	ReasonDaily Reason = "daily-bucket"
	// ReasonWeekly: the snapshot is the newest one in its ISO week bucket.
	ReasonWeekly Reason = "weekly-bucket"
	// ReasonMonthly: the snapshot is the newest one in its local-month bucket.
	ReasonMonthly Reason = "monthly-bucket"
	// ReasonYearly: the snapshot is the newest one in its local-year bucket.
	ReasonYearly Reason = "yearly-bucket"
)

// Decision is the retain/delete verdict for one input snapshot.
type Decision struct {
	SnapshotID string
	Source     string
	// Keep is true when the snapshot must be retained, false when it may be
	// deleted.
	Keep    bool
	Reasons []Reason
}

// Warning is a non-fatal note attached to a plan.
type Warning struct {
	SnapshotID string
	Source     string
	Message    string
}

// PlanResult is the result of planning: a decision for every input snapshot
// plus any warnings. It carries no file paths, only snapshot IDs, sources and
// reasons.
type PlanResult struct {
	At        time.Time
	Decisions []Decision
	Warnings  []Warning
}

// Deletions returns the decisions that ask for a snapshot to be deleted, in
// plan order.
func (p PlanResult) Deletions() []Decision {
	var out []Decision
	for _, d := range p.Decisions {
		if !d.Keep {
			out = append(out, d)
		}
	}
	return out
}

// Decision looks up the decision for a snapshot ID. The second result is false
// when the ID is not part of the plan.
func (p PlanResult) Decision(id string) (Decision, bool) {
	for _, d := range p.Decisions {
		if d.SnapshotID == id {
			return d, true
		}
	}
	return Decision{}, false
}
