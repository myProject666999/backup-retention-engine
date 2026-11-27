package retention

import (
	"context"
	"testing"
	"time"
)

func TestSystemAndFakeClock(t *testing.T) {
	before := time.Now()
	got := SystemClock{}.Now()
	after := time.Now()
	if got.Before(before) || got.After(after) {
		t.Fatalf("SystemClock.Now() = %v outside [%v,%v]", got, before, after)
	}

	frozen := utc("2026-03-10T00:00:00Z")
	fc := NewFakeClock(frozen)
	if !fc.Now().Equal(frozen) {
		t.Fatalf("fake clock = %v", fc.Now())
	}
	fc.Advance(90 * time.Second)
	if !fc.Now().Equal(frozen.Add(90 * time.Second)) {
		t.Fatalf("advance = %v", fc.Now())
	}
	next := utc("2027-01-01T00:00:00Z")
	fc.Set(next)
	if !fc.Now().Equal(next) {
		t.Fatalf("set = %v", fc.Now())
	}
}

func TestMemoryStoreLifecycle(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	if got, err := store.List(ctx); err != nil || len(got) != 0 {
		t.Fatalf("empty store: %v %v", got, err)
	}
	s := Snapshot{ID: "x", TakenAt: utc("2026-01-01T00:00:00Z")}
	store.Put(s)
	if got, err := store.Get(ctx, "x"); err != nil || got.ID != "x" {
		t.Fatalf("Get after Put: %v err=%v", got, err)
	}
	if _, err := store.Get(ctx, "missing"); err != ErrNotFound {
		t.Fatalf("missing Get err = %v, want ErrNotFound", err)
	}
	if err := store.SetLockUntil(ctx, "missing", time.Now()); err != ErrNotFound {
		t.Fatalf("missing SetLock err = %v, want ErrNotFound", err)
	}
	until := utc("2026-05-01T00:00:00Z")
	if err := store.SetLockUntil(ctx, "x", until); err != nil {
		t.Fatalf("SetLockUntil: %v", err)
	}
	got, _ := store.Get(ctx, "x")
	if !got.LockUntil.Equal(until) {
		t.Fatalf("lock deadline = %v", got.LockUntil)
	}
	// List is ordered by ID.
	store.Put(Snapshot{ID: "a"})
	list, _ := store.List(ctx)
	if list[0].ID != "a" || list[1].ID != "x" {
		t.Fatalf("List order = %v", list)
	}
	if err := store.Delete(ctx, "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, "x"); err != ErrNotFound {
		t.Fatalf("delete failed: %v", err)
	}
}

func TestPlanDecisionLookupAndNoFilePaths(t *testing.T) {
	res := mustPlan(t, planNow, fixtureSnapshots(),
		Policy{LastN: 1}, sampleConfig)
	d, ok := res.Decision("s13")
	if !ok || !d.Keep || d.Source != "db" {
		t.Fatalf("Decision lookup = %+v ok=%v", d, ok)
	}
	if _, ok := res.Decision("does-not-exist"); ok {
		t.Fatal("missing ID must report ok=false")
	}
	// Every present decision carries its identity.
	for _, d := range res.Decisions {
		if d.SnapshotID == "" {
			t.Fatalf("decision missing ID: %+v", d)
		}
	}
}

func TestZeroOffsetConfig(t *testing.T) {
	// With zero offset, local time equals UTC: 15:59Z and 16:00Z stay in the
	// same UTC day, unlike the UTC+8 boundary.
	snaps := []Snapshot{
		{ID: "a", TakenAt: utc("2026-02-28T16:00:00Z")},
		{ID: "b", TakenAt: utc("2026-02-28T15:59:00Z")},
	}
	res := mustPlan(t, utc("2026-03-01T00:00:00Z"), snaps,
		Policy{Days: 1}, Config{Offset: 0})
	if !keptIDs(t, res)["a"] || keptIDs(t, res)["b"] {
		t.Fatalf("zero-offset day bucket wrong: %+v", res.Decisions)
	}
}

func TestEmptyInputPlan(t *testing.T) {
	res, err := Plan(planNow, nil, Policy{LastN: 1}, sampleConfig)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Decisions) != 0 || len(res.Warnings) != 0 {
		t.Fatalf("empty input should yield empty plan: %+v", res)
	}
	if dels := res.Deletions(); len(dels) != 0 {
		t.Fatalf("empty plan deletions = %v", dels)
	}
}

func TestSnapshotHasTag(t *testing.T) {
	s := Snapshot{}
	if s.HasTag(KeepTag) {
		t.Fatal("nil tag set must report no tags")
	}
	s.Tags = map[string]struct{}{"other": {}}
	if s.HasTag(KeepTag) {
		t.Fatal("unrelated tag must not match keep")
	}
	s.Tags[KeepTag] = struct{}{}
	if !s.HasTag(KeepTag) {
		t.Fatal("keep tag must match")
	}
}
