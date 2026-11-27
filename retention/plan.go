package retention

import (
	"sort"
	"time"
)

// reasonBits is the union of retention reasons accumulated for one snapshot.
type reasonBits uint8

const (
	bitLastN reasonBits = 1 << iota
	bitDaily
	bitWeekly
	bitMonthly
	bitYearly
)

// bucket keys identify calendar buckets in local wall-clock time. Local time
// is the snapshot instant shifted by the configured fixed offset, read as UTC
// so that no system time zone data is ever consulted.

type dayKey struct {
	year  int
	month time.Month
	day   int
}

type weekKey struct {
	isoYear int
	isoWeek int
}

type monthKey struct {
	year  int
	month time.Month
}

type yearKey struct {
	year int
}

// localTime returns the instant t shifted by offset, represented in UTC so
// that its calendar fields are the local wall-clock fields. time.ISOWeek and
// the date accessors on this value therefore all work in the configured local
// time without loading any time zone.
func localTime(t time.Time, offset time.Duration) time.Time {
	return t.Add(offset).UTC()
}

func dayBucket(t time.Time) dayKey {
	return dayKey{year: t.Year(), month: t.Month(), day: t.Day()}
}

func weekBucket(t time.Time) weekKey {
	y, w := t.ISOWeek()
	return weekKey{isoYear: y, isoWeek: w}
}

func monthBucket(t time.Time) monthKey {
	return monthKey{year: t.Year(), month: t.Month()}
}

func yearBucket(t time.Time) yearKey {
	return yearKey{year: t.Year()}
}

// markBuckets scans indices from newest to oldest and marks the newest
// snapshot of each distinct bucket until limit different buckets have been
// seen. Empty time periods contain no snapshots and therefore consume no
// slots.
func markBuckets[K comparable](indices []int, limit int, bits map[string]reasonBits, bit reasonBits, snaps []Snapshot, key func(int) K) {
	if limit <= 0 {
		return
	}
	seen := make(map[K]struct{}, limit)
	for _, idx := range indices {
		k := key(idx)
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		bits[snaps[idx].ID] |= bit
		if len(seen) >= limit {
			return
		}
	}
}

// isProtected reports whether s is protected at time now: it carries the keep
// tag, or the lock deadline is strictly after now. A deadline equal to now is
// expired and no longer protects the snapshot.
func isProtected(s Snapshot, now time.Time) (bool, []Reason) {
	var reasons []Reason
	if s.HasTag(KeepTag) {
		reasons = append(reasons, ReasonProtectedKeep)
	}
	if !s.LockUntil.IsZero() && now.Before(s.LockUntil) {
		reasons = append(reasons, ReasonProtectedLock)
	}
	return len(reasons) > 0, reasons
}

// newer reports whether snapshot a is newer than b: later TakenAt wins; on
// equal instants the larger ID (lexicographic byte order) wins.
func newer(a, b Snapshot) bool {
	if !a.TakenAt.Equal(b.TakenAt) {
		return a.TakenAt.After(b.TakenAt)
	}
	return a.ID > b.ID
}

// canonicalReasons expands a reason bit set into Reasons in a fixed order.
func canonicalReasons(bits reasonBits) []Reason {
	var out []Reason
	if bits&bitLastN != 0 {
		out = append(out, ReasonLastN)
	}
	if bits&bitDaily != 0 {
		out = append(out, ReasonDaily)
	}
	if bits&bitWeekly != 0 {
		out = append(out, ReasonWeekly)
	}
	if bits&bitMonthly != 0 {
		out = append(out, ReasonMonthly)
	}
	if bits&bitYearly != 0 {
		out = append(out, ReasonYearly)
	}
	return out
}

// planSource plans one source independently. Snapshots of different sources
// never share slots, and protected snapshots consume none.
func planSource(snaps []Snapshot, policy Policy, now time.Time, offset time.Duration) (map[string]reasonBits, []Warning) {
	// Newest first; ties broken by larger ID.
	sort.Slice(snaps, func(i, j int) bool { return newer(snaps[i], snaps[j]) })

	bits := make(map[string]reasonBits, len(snaps))
	warnings := make([]Warning, 0)
	regular := make([]int, 0, len(snaps))

	for i, s := range snaps {
		if s.TakenAt.After(now) {
			warnings = append(warnings, Warning{
				SnapshotID: s.ID,
				Source:     s.Source,
				Message:    WarnFutureSnapshot,
			})
		}
		if protected, _ := isProtected(s, now); protected {
			// Protected snapshots are kept unconditionally, do not join the
			// rule scan, occupy no slots and influence no bucket selection.
			continue
		}
		regular = append(regular, i)
	}

	// Last N: the first N regular snapshots in newest-to-oldest order.
	for i := 0; i < policy.LastN && i < len(regular); i++ {
		bits[snaps[regular[i]].ID] |= bitLastN
	}

	markBuckets(regular, policy.Days, bits, bitDaily, snaps, func(i int) dayKey {
		return dayBucket(localTime(snaps[i].TakenAt, offset))
	})
	markBuckets(regular, policy.Weeks, bits, bitWeekly, snaps, func(i int) weekKey {
		return weekBucket(localTime(snaps[i].TakenAt, offset))
	})
	markBuckets(regular, policy.Months, bits, bitMonthly, snaps, func(i int) monthKey {
		return monthBucket(localTime(snaps[i].TakenAt, offset))
	})
	markBuckets(regular, policy.Years, bits, bitYearly, snaps, func(i int) yearKey {
		return yearBucket(localTime(snaps[i].TakenAt, offset))
	})

	return bits, warnings
}

// Plan is a pure function: given the current time, a snapshot list and a
// policy, it returns a retain/delete decision for every snapshot. It has no
// side effects and never consults global state.
//
// Sources are planned independently; the empty source string is treated as
// its own source. Protected snapshots (keep tag or unexpired lock) are always
// retained with no slot consumed. All other snapshots are scanned newest to
// oldest (ties: larger ID is newer) and retained by the LastN, day, ISO-week,
// month and year rules; the rule results are unioned and a snapshot may carry
// several reasons.
func Plan(now time.Time, snapshots []Snapshot, policy Policy, cfg Config) (PlanResult, error) {
	if err := policy.Validate(); err != nil {
		return PlanResult{At: now}, err
	}

	bySource := make(map[string][]Snapshot)
	var sources []string
	for _, s := range snapshots {
		if _, ok := bySource[s.Source]; !ok {
			sources = append(sources, s.Source)
		}
		bySource[s.Source] = append(bySource[s.Source], s)
	}
	sort.Strings(sources)

	bitsBySource := make(map[string]map[string]reasonBits, len(sources))
	var warnings []Warning
	for _, src := range sources {
		b, w := planSource(bySource[src], policy, now, cfg.Offset)
		bitsBySource[src] = b
		warnings = append(warnings, w...)
	}

	// Emit decisions in a deterministic global order: source ascending, then
	// the same newest-to-oldest order as the scan.
	decisions := make([]Decision, 0, len(snapshots))
	for _, src := range sources {
		snaps := bySource[src]
		sort.Slice(snaps, func(i, j int) bool { return newer(snaps[i], snaps[j]) })
		for _, s := range snaps {
			d := Decision{SnapshotID: s.ID, Source: s.Source}
			if protected, reasons := isProtected(s, now); protected {
				d.Keep = true
				d.Reasons = reasons
			} else if r := canonicalReasons(bitsBySource[src][s.ID]); len(r) > 0 {
				d.Keep = true
				d.Reasons = r
			}
			decisions = append(decisions, d)
		}
	}

	return PlanResult{At: now, Decisions: decisions, Warnings: warnings}, nil
}
