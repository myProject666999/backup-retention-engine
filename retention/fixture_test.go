package retention

import (
	"testing"
	"time"
)

// utc parses an RFC3339 timestamp; all fixed-sample instants are given in UTC.
func utc(ts string) time.Time {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		panic(err)
	}
	return t
}

func keepTags() map[string]struct{} {
	return map[string]struct{}{KeepTag: {}}
}

// planNow is the fixed sample's current time: 2026-03-10T00:00 local in the
// UTC+8 zone, i.e. 2026-03-09T16:00Z.
var planNow = utc("2026-03-09T16:00:00Z")

// sampleConfig is the UTC+8 fixed offset used by the fixed samples.
var sampleConfig = Config{Offset: 8 * time.Hour}

// fixtureSnapshots builds the thirteen fixed-sample snapshots. All instants
// are UTC; bucket boundaries are evaluated after shifting by the configured
// offset (UTC+8 unless a test overrides it).
func fixtureSnapshots() []Snapshot {
	lockDeadline := utc("2026-04-01T00:00:00Z")
	return []Snapshot{
		{ID: "s01", Source: "db", TakenAt: utc("2025-12-28T10:00:00Z")},
		{ID: "s02", Source: "db", TakenAt: utc("2025-12-31T17:30:00Z")},
		{ID: "s03", Source: "db", TakenAt: utc("2026-01-04T15:59:00Z")},
		{ID: "s04", Source: "db", TakenAt: utc("2026-01-04T16:00:00Z")},
		{ID: "s05", Source: "db", TakenAt: utc("2026-02-10T08:00:00Z"), Tags: keepTags()},
		{ID: "s06", Source: "db", TakenAt: utc("2026-02-27T20:00:00Z"), LockUntil: lockDeadline},
		{ID: "s07", Source: "db", TakenAt: utc("2026-02-28T15:59:00Z")},
		{ID: "s08", Source: "db", TakenAt: utc("2026-02-28T16:00:00Z")},
		{ID: "s09", Source: "db", TakenAt: utc("2026-03-05T01:00:00Z")},
		{ID: "s10", Source: "db", TakenAt: utc("2026-03-05T09:00:00Z")},
		{ID: "s11", Source: "db", TakenAt: utc("2026-03-07T12:00:00Z")},
		{ID: "s12", Source: "db", TakenAt: utc("2026-03-09T02:00:00Z")},
		{ID: "s13", Source: "db", TakenAt: utc("2026-03-09T15:30:00Z")},
	}
}

func mustPlan(t *testing.T, now time.Time, snaps []Snapshot, p Policy, cfg Config) PlanResult {
	t.Helper()
	res, err := Plan(now, snaps, p, cfg)
	if err != nil {
		t.Fatalf("Plan returned unexpected error: %v", err)
	}
	return res
}

func keptIDs(t *testing.T, res PlanResult) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, d := range res.Decisions {
		if d.Keep {
			out[d.SnapshotID] = true
		}
	}
	return out
}

func deletedIDs(t *testing.T, res PlanResult) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, d := range res.Decisions {
		if !d.Keep {
			out[d.SnapshotID] = true
		}
	}
	return out
}

func reasonSet(t *testing.T, res PlanResult, id string) map[Reason]bool {
	t.Helper()
	d, ok := res.Decision(id)
	if !ok {
		t.Fatalf("no decision for %s", id)
	}
	out := map[Reason]bool{}
	for _, r := range d.Reasons {
		out[r] = true
	}
	return out
}

func assertSetEquals(t *testing.T, got map[string]bool, want []string, label string) {
	t.Helper()
	wantSet := map[string]bool{}
	for _, id := range want {
		wantSet[id] = true
	}
	if len(got) != len(wantSet) {
		t.Fatalf("%s: got %v, want %v", label, got, wantSet)
	}
	for id := range wantSet {
		if !got[id] {
			t.Errorf("%s: missing %q; got %v, want %v", label, id, got, wantSet)
		}
	}
	for id := range got {
		if !wantSet[id] {
			t.Errorf("%s: unexpected %q; got %v, want %v", label, id, got, wantSet)
		}
	}
}
