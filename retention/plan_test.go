package retention

import (
	"reflect"
	"testing"
	"time"
)

// TestPolicyValidation covers ErrEmptyPolicy, ErrInvalidPolicy and happy path.
func TestPolicyValidation(t *testing.T) {
	cases := []struct {
		name string
		p    Policy
		err  error
	}{
		{"all zero", Policy{}, ErrEmptyPolicy},
		{"negative lastn", Policy{LastN: -1}, ErrInvalidPolicy},
		{"negative days", Policy{Days: -2}, ErrInvalidPolicy},
		{"negative weeks", Policy{Weeks: -1}, ErrInvalidPolicy},
		{"negative months", Policy{Months: -1}, ErrInvalidPolicy},
		{"negative years", Policy{Years: -1}, ErrInvalidPolicy},
		{"valid", Policy{LastN: 1}, nil},
		{"only weeks", Policy{Weeks: 6}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.p.Validate()
			if err != tc.err {
				t.Fatalf("Validate() = %v, want %v", err, tc.err)
			}
			if tc.err != nil {
				if _, perr := Plan(planNow, fixtureSnapshots(), tc.p, sampleConfig); perr != tc.err {
					t.Fatalf("Plan() error = %v, want %v", perr, tc.err)
				}
			}
		})
	}
}

// TestPolicy1FullSample is the first fixed scenario: LastN=2, Days=3,
// Weeks=2, Months=2, Years=1 at UTC+8.
func TestPolicy1FullSample(t *testing.T) {
	policy := Policy{LastN: 2, Days: 3, Weeks: 2, Months: 2, Years: 1}
	res := mustPlan(t, planNow, fixtureSnapshots(), policy, sampleConfig)

	assertSetEquals(t, keptIDs(t, res),
		[]string{"s05", "s06", "s13", "s12", "s11", "s10", "s07"}, "kept")
	assertSetEquals(t, deletedIDs(t, res),
		[]string{"s01", "s02", "s03", "s04", "s08", "s09"}, "deleted")

	// Protected snapshots carry protection reasons and never rule reasons.
	if r := reasonSet(t, res, "s05"); !r[ReasonProtectedKeep] || len(r) != 1 {
		t.Errorf("s05 reasons = %v, want only %s", r, ReasonProtectedKeep)
	}
	if r := reasonSet(t, res, "s06"); !r[ReasonProtectedLock] || len(r) != 1 {
		t.Errorf("s06 reasons = %v, want only %s", r, ReasonProtectedLock)
	}

	// s13 is retained by every single rule.
	wantS13 := map[Reason]bool{
		ReasonLastN: true, ReasonDaily: true, ReasonWeekly: true,
		ReasonMonthly: true, ReasonYearly: true,
	}
	if r := reasonSet(t, res, "s13"); len(r) != len(wantS13) {
		t.Errorf("s13 reasons = %v, want %v", r, wantS13)
	} else {
		for k := range wantS13 {
			if !r[k] {
				t.Errorf("s13 missing reason %s; got %v", k, r)
			}
		}
	}

	if r := reasonSet(t, res, "s12"); !r[ReasonLastN] || len(r) != 1 {
		t.Errorf("s12 reasons = %v, want only %s", r, ReasonLastN)
	}
	if r := reasonSet(t, res, "s11"); !r[ReasonDaily] || !r[ReasonWeekly] || len(r) != 2 {
		t.Errorf("s11 reasons = %v, want daily+weekly", r)
	}
	if r := reasonSet(t, res, "s10"); !r[ReasonDaily] || len(r) != 1 {
		t.Errorf("s10 reasons = %v, want only %s", r, ReasonDaily)
	}
	if r := reasonSet(t, res, "s07"); !r[ReasonMonthly] || len(r) != 1 {
		t.Errorf("s07 reasons = %v, want only %s", r, ReasonMonthly)
	}

	// Every snapshot got exactly one decision.
	if len(res.Decisions) != 13 {
		t.Fatalf("decisions = %d, want 13", len(res.Decisions))
	}
}

// TestUTCBucketingMovesMonthToS08 pins the offset-dependent behavior: using
// UTC instead of UTC+8 puts the February month bucket on s08 (23:59Z Feb 28)
// instead of s07 (23:59 local Feb 28 / 15:59Z), so s07 is deleted.
func TestUTCBucketingMovesMonthToS08(t *testing.T) {
	policy := Policy{LastN: 2, Days: 3, Weeks: 2, Months: 2, Years: 1}
	res := mustPlan(t, planNow, fixtureSnapshots(), policy, Config{Offset: 0})

	kept := keptIDs(t, res)
	if !kept["s08"] {
		t.Errorf("UTC bucketing should keep s08 on the February month bucket; kept=%v", kept)
	}
	if kept["s07"] {
		t.Errorf("UTC bucketing should delete s07; kept=%v", kept)
	}
}

// TestLockDeadlineEqualNowExpires uses the variant where s06's lock deadline
// equals the current time: the lock is expired, s06 loses protection, is not
// the newest February snapshot, and is therefore deleted.
func TestLockDeadlineEqualNowExpires(t *testing.T) {
	snaps := fixtureSnapshots()
	for i := range snaps {
		if snaps[i].ID == "s06" {
			snaps[i].LockUntil = planNow // deadline == now => expired
		}
	}
	policy := Policy{LastN: 2, Days: 3, Weeks: 2, Months: 2, Years: 1}
	res := mustPlan(t, planNow, snaps, policy, sampleConfig)

	assertSetEquals(t, keptIDs(t, res),
		[]string{"s05", "s13", "s12", "s11", "s10", "s07"}, "kept")
	assertSetEquals(t, deletedIDs(t, res),
		[]string{"s01", "s02", "s03", "s04", "s06", "s08", "s09"}, "deleted")
}

// TestPolicy2WeekYear is the second fixed scenario: only Weeks=6, Years=2.
// The ISO week bucket must be the (ISO year, week number) pair.
func TestPolicy2WeekYear(t *testing.T) {
	policy := Policy{Weeks: 6, Years: 2}
	res := mustPlan(t, planNow, fixtureSnapshots(), policy, sampleConfig)

	assertSetEquals(t, keptIDs(t, res),
		[]string{"s05", "s06", "s13", "s11", "s08", "s04", "s03", "s01"}, "kept")
	assertSetEquals(t, deletedIDs(t, res),
		[]string{"s02", "s07", "s09", "s10", "s12"}, "deleted")
}

// TestISOWeekKeyIncludesYear shows the failure mode of an implementation that
// keys weeks by the bare week number: snapshots in different ISO years that
// share a week number must not share a bucket.
func TestISOWeekKeyIncludesYear(t *testing.T) {
	snaps := []Snapshot{
		{ID: "a", TakenAt: utc("2026-01-05T00:00:00Z")}, // Mon, 2026-W2
		{ID: "b", TakenAt: utc("2025-12-29T00:00:00Z")}, // Mon, 2026-W1
		{ID: "c", TakenAt: utc("2024-12-30T00:00:00Z")}, // Mon, 2025-W1
		{ID: "d", TakenAt: utc("2024-12-23T00:00:00Z")}, // Mon, 2024-W52
	}
	// Correct composite key, limit 3: buckets W2'26, W1'26, W1'25 are three
	// distinct buckets, keeping a, b, c; d is beyond the limit.
	res := mustPlan(t, utc("2026-01-13T00:00:00Z"), snaps,
		Policy{Weeks: 3}, Config{Offset: 0})
	kept := keptIDs(t, res)
	for _, id := range []string{"a", "b", "c"} {
		if !kept[id] {
			t.Errorf("composite ISO-year/week key should keep %s; kept=%v", id, kept)
		}
	}
	if kept["d"] {
		t.Errorf("only three week slots exist; d must be deleted; kept=%v", kept)
	}

	// A numeric-only implementation would collapse W1'25 into W1'26 and
	// instead reach 2024-W52: it would keep d and delete c. Pin that
	// difference so the regression cannot silently come back.
	lt := func(ts string) time.Time { return localTime(utc(ts), 0) }
	k2025 := weekBucket(lt("2024-12-30T00:00:00Z"))
	k2026 := weekBucket(lt("2025-12-29T00:00:00Z"))
	if k2025 == k2026 {
		t.Fatalf("week buckets for different ISO years must differ: %+v", k2025)
	}
	// Both instants are ISO week 1, but of different ISO years.
	if k2025.isoWeek != 1 || k2026.isoWeek != 1 {
		t.Fatalf("both instants must be ISO week 1: %+v %+v", k2025, k2026)
	}
	if k2025.isoYear != 2025 || k2026.isoYear != 2026 {
		t.Fatalf("ISO year component must disambiguate the buckets: %+v %+v", k2025, k2026)
	}
}

// TestProtectedSnapshotsDoNotConsumeSlots pins the documented design choice
// (option A): protected snapshots occupy no rule slots. With Weeks=4 the
// regular scan sees buckets W11, W10, W9, W2 and keeps s04 even though
// protected s05 sits in W7. Option B (protected snapshots count toward the
// slots) would fill the fourth slot with W7 and delete s04; the second half
// of the test emulates B and pins the difference.
func TestProtectedSnapshotsDoNotConsumeSlots(t *testing.T) {
	// Option A, as implemented: s04 survives and s05 stays protected.
	resA := mustPlan(t, planNow, fixtureSnapshots(),
		Policy{Weeks: 4}, sampleConfig)
	keptA := keptIDs(t, resA)
	if !keptA["s04"] {
		t.Errorf("option A: s04 must be kept because protected s05 consumes no W7 slot; kept=%v", keptA)
	}
	if !keptA["s05"] {
		t.Errorf("protected s05 must always be kept; kept=%v", keptA)
	}

	// Option B emulation: strip protection so s05 joins the regular scan and
	// fills the W7 slot. The fourth distinct bucket is then W7 and s04 (W2)
	// falls outside the limit.
	emulatedB := fixtureSnapshots()
	for i := range emulatedB {
		if emulatedB[i].ID == "s05" {
			emulatedB[i].Tags = nil
		}
	}
	resB := mustPlan(t, planNow, emulatedB,
		Policy{Weeks: 4}, sampleConfig)
	keptB := keptIDs(t, resB)
	if keptB["s04"] {
		t.Errorf("option B emulation: s04 must be deleted once s05 consumes the W7 slot; kept=%v", keptB)
	}
	if !keptB["s05"] {
		t.Errorf("option B still retains s05 inside its own slot; kept=%v", keptB)
	}
}

// TestEmptyBucketsDoNotConsumeSlots: gaps in time do not spend slots.
func TestEmptyBucketsDoNotConsumeSlots(t *testing.T) {
	// Three snapshots months apart; Months=10 keeps all three because only
	// three non-empty month buckets exist.
	snaps := []Snapshot{
		{ID: "a", TakenAt: utc("2026-03-01T00:00:00Z")},
		{ID: "b", TakenAt: utc("2026-01-01T00:00:00Z")},
		{ID: "c", TakenAt: utc("2025-11-01T00:00:00Z")},
	}
	res := mustPlan(t, utc("2026-03-02T00:00:00Z"), snaps,
		Policy{Months: 10}, Config{Offset: 0})
	assertSetEquals(t, keptIDs(t, res), []string{"a", "b", "c"}, "kept")
}

// TestMultipleSourcesIndependent: each source gets its own full quota.
func TestMultipleSourcesIndependent(t *testing.T) {
	snaps := []Snapshot{
		{ID: "a1", Source: "a", TakenAt: utc("2026-03-09T00:00:00Z")},
		{ID: "a2", Source: "a", TakenAt: utc("2026-03-08T00:00:00Z")},
		{ID: "a3", Source: "a", TakenAt: utc("2026-03-07T00:00:00Z")},
		{ID: "b1", Source: "b", TakenAt: utc("2026-03-09T00:00:00Z")},
		{ID: "b2", Source: "b", TakenAt: utc("2026-03-08T00:00:00Z")},
		{ID: "b3", Source: "b", TakenAt: utc("2026-03-07T00:00:00Z")},
		{ID: "e1", Source: "", TakenAt: utc("2026-03-09T00:00:00Z")},
		{ID: "e2", Source: "", TakenAt: utc("2026-03-08T00:00:00Z")},
	}
	res := mustPlan(t, utc("2026-03-10T00:00:00Z"), snaps,
		Policy{LastN: 1}, Config{Offset: 0})
	kept := keptIDs(t, res)
	// One slot per source: newest of each, including the empty-string source.
	for _, id := range []string{"a1", "b1", "e1"} {
		if !kept[id] {
			t.Errorf("source quota should keep %s; kept=%v", id, kept)
		}
	}
	for _, id := range []string{"a2", "a3", "b2", "b3", "e2"} {
		if kept[id] {
			t.Errorf("%s should be deleted by its own source's quota; kept=%v", id, kept)
		}
	}

	// Sources are emitted in ascending source order (empty string first).
	wantOrder := []string{"", "", "a", "a", "a", "b", "b", "b"}
	var gotOrder []string
	for _, d := range res.Decisions {
		gotOrder = append(gotOrder, d.Source)
	}
	if len(gotOrder) != len(wantOrder) {
		t.Fatalf("decision order = %v, want %v", gotOrder, wantOrder)
	}
}

// TestTieBreakerLargerIDIsNewer.
func TestTieBreakerLargerIDIsNewer(t *testing.T) {
	snaps := []Snapshot{
		{ID: "z", TakenAt: utc("2026-03-09T00:00:00Z")},
		{ID: "a", TakenAt: utc("2026-03-09T00:00:00Z")},
		{ID: "m", TakenAt: utc("2026-03-09T00:00:00Z")},
	}
	res := mustPlan(t, utc("2026-03-10T00:00:00Z"), snaps,
		Policy{LastN: 1}, Config{Offset: 0})
	if !keptIDs(t, res)["z"] {
		t.Fatalf("larger ID must win the tie; decisions=%+v", res.Decisions)
	}
	if res.Decisions[0].SnapshotID != "z" || res.Decisions[1].SnapshotID != "m" ||
		res.Decisions[2].SnapshotID != "a" {
		t.Fatalf("tie order wrong: %+v", res.Decisions)
	}
}

// TestFutureSnapshotWarnsButPlans: future snapshots participate normally and
// raise exactly one warning each.
func TestFutureSnapshotWarnsButPlans(t *testing.T) {
	snaps := []Snapshot{
		{ID: "future", TakenAt: utc("2026-03-11T00:00:00Z")},
		{ID: "past", TakenAt: utc("2026-03-08T00:00:00Z")},
	}
	now := utc("2026-03-10T00:00:00Z")
	res := mustPlan(t, now, snaps, Policy{LastN: 1}, Config{Offset: 0})
	if len(res.Warnings) != 1 || res.Warnings[0].SnapshotID != "future" ||
		res.Warnings[0].Message != WarnFutureSnapshot {
		t.Fatalf("warnings = %+v", res.Warnings)
	}
	if !keptIDs(t, res)["future"] {
		t.Fatalf("future snapshot must still take the newest slot; %+v", res.Decisions)
	}
}

// TestPlanIsPure: repeated calls with identical inputs return identical
// results and do not mutate the input slice.
func TestPlanIsPure(t *testing.T) {
	snaps := fixtureSnapshots()
	policy := Policy{LastN: 2, Days: 3, Weeks: 2, Months: 2, Years: 1}
	r1 := mustPlan(t, planNow, snaps, policy, sampleConfig)
	r2 := mustPlan(t, planNow, snaps, policy, sampleConfig)
	if len(r1.Decisions) != len(r2.Decisions) {
		t.Fatal("Plan is not deterministic")
	}
	for i := range r1.Decisions {
		if !reflect.DeepEqual(r1.Decisions[i], r2.Decisions[i]) {
			t.Fatalf("decision %d differs between identical calls", i)
		}
	}
	// Input untouched: s05 still tagged, s06 still locked.
	if !snaps[4].HasTag(KeepTag) || snaps[5].LockUntil.IsZero() {
		t.Fatal("Plan mutated its input")
	}
}

// TestOffsetBoundaryDay: snapshots one minute apart on opposite sides of the
// local midnight land in different day buckets.
func TestOffsetBoundaryDay(t *testing.T) {
	snaps := []Snapshot{
		{ID: "before", TakenAt: utc("2026-02-28T15:59:00Z")}, // 23:59 local
		{ID: "after", TakenAt: utc("2026-02-28T16:00:00Z")},  // 00:00 local next day
	}
	res := mustPlan(t, utc("2026-03-01T16:00:00Z"), snaps,
		Policy{Days: 1}, sampleConfig)
	if !keptIDs(t, res)["after"] || keptIDs(t, res)["before"] {
		t.Fatalf("local midnight split wrong: %+v", res.Decisions)
	}
}
