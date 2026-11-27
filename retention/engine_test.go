package retention

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTestEngine(t *testing.T, store Store, clock Clock, cfg Config) (*Engine, string) {
	t.Helper()
	dir := t.TempDir()
	journalPath := filepath.Join(dir, "journal.log")
	j, err := OpenJournal(journalPath)
	if err != nil {
		t.Fatalf("OpenJournal: %v", err)
	}
	e, err := NewEngine(store, j, clock, cfg)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	t.Cleanup(func() { _ = e.Close() })
	return e, journalPath
}

func policy1() Policy { return Policy{LastN: 2, Days: 3, Weeks: 2, Months: 2, Years: 1} }

// TestApplyDeletesCondemnedSnapshots: Apply executes the plan and the
// follow-up plan over the survivors has nothing left to delete.
func TestApplyDeletesCondemnedSnapshots(t *testing.T) {
	store := NewMemoryStore(fixtureSnapshots()...)
	clock := NewFakeClock(planNow)
	e, _ := newTestEngine(t, store, clock, sampleConfig)

	report, err := e.Apply(context.Background(), policy1(), mustList(t, store))
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	assertSetEquals(t, sliceSet(report.Deleted),
		[]string{"s01", "s02", "s03", "s04", "s08", "s09"}, "deleted")
	if len(report.Skipped) != 0 {
		t.Fatalf("unexpected skips: %+v", report.Skipped)
	}

	// Survivors are exactly the kept set.
	survivors := mustList(t, store)
	if len(survivors) != 7 {
		t.Fatalf("survivors = %d, want 7", len(survivors))
	}
	// Re-plan with the same inputs: no further deletions.
	replan := mustPlan(t, planNow, survivors, policy1(), sampleConfig)
	if len(replan.Deletions()) != 0 {
		t.Fatalf("re-plan after Apply still condemns: %+v", replan.Deletions())
	}
	// Re-applying is a no-op and returns an empty report.
	report2, err := e.Apply(context.Background(), policy1(), mustList(t, store))
	if err != nil || len(report2.Deleted) != 0 || len(report2.Skipped) != 0 {
		t.Fatalf("second Apply should be no-op, got %+v err=%v", report2, err)
	}
}

// TestApplyEmptyPolicyDeletesNothing.
func TestApplyEmptyPolicyDeletesNothing(t *testing.T) {
	store := NewMemoryStore(fixtureSnapshots()...)
	e, _ := newTestEngine(t, store, NewFakeClock(planNow), sampleConfig)
	report, err := e.Apply(context.Background(), Policy{}, mustList(t, store))
	if err != ErrEmptyPolicy {
		t.Fatalf("err = %v, want ErrEmptyPolicy", err)
	}
	if len(report.Deleted) != 0 || len(mustList(t, store)) != 13 {
		t.Fatal("empty policy must delete nothing")
	}
}

// TestApplyRechecksLock: a lock extended after planning must protect the
// snapshot at apply time even though the supplied catalog still condemns it.
// The catalog argument represents the plan-time view; the store is the
// execution-time truth that the recheck consults.
func TestApplyRechecksLock(t *testing.T) {
	original := fixtureSnapshots()
	store := NewMemoryStore(original...)
	clock := NewFakeClock(planNow)
	e, _ := newTestEngine(t, store, clock, sampleConfig)

	// s09 is condemned by policy1; extend its lock in the store only, so the
	// catalog passed to Apply still reflects the stale, unprotected view.
	newDeadline := planNow.Add(24 * time.Hour)
	if err := e.SetLock(context.Background(), "s09", newDeadline); err != nil {
		t.Fatalf("SetLock: %v", err)
	}

	report, err := e.Apply(context.Background(), policy1(), original)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if sliceSet(report.Deleted)["s09"] {
		t.Fatal("locked-after-plan snapshot must not be deleted")
	}
	if len(report.Skipped) != 1 || report.Skipped[0].SnapshotID != "s09" {
		t.Fatalf("skips = %+v, want s09", report.Skipped)
	}
	if !containsReason(report.Skipped[0].Reasons, ReasonProtectedLock) {
		t.Fatalf("skip reasons = %+v", report.Skipped[0].Reasons)
	}
	if _, err := store.Get(context.Background(), "s09"); err != nil {
		t.Fatalf("s09 must still exist: %v", err)
	}
}

// TestApplyRechecksKeepTag: adding the keep tag after planning skips deletion.
func TestApplyRechecksKeepTag(t *testing.T) {
	original := fixtureSnapshots()
	store := NewMemoryStore(original...)
	e, _ := newTestEngine(t, store, NewFakeClock(planNow), sampleConfig)

	snap, _ := store.Get(context.Background(), "s08")
	snap.Tags = keepTags()
	store.Put(snap)

	report, err := e.Apply(context.Background(), policy1(), original)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if sliceSet(report.Deleted)["s08"] {
		t.Fatal("newly tagged snapshot must not be deleted")
	}
	if len(report.Skipped) != 1 || report.Skipped[0].SnapshotID != "s08" ||
		!containsReason(report.Skipped[0].Reasons, ReasonProtectedKeep) {
		t.Fatalf("skips = %+v", report.Skipped)
	}
}

// TestSetLockExtensionOnly.
func TestSetLockExtensionOnly(t *testing.T) {
	store := NewMemoryStore(fixtureSnapshots()...)
	e, _ := newTestEngine(t, store, NewFakeClock(planNow), sampleConfig)
	ctx := context.Background()
	original := utc("2026-04-01T00:00:00Z")

	// Extending works.
	if err := e.SetLock(ctx, "s06", original.Add(time.Hour)); err != nil {
		t.Fatalf("extend: %v", err)
	}
	got, _ := store.Get(ctx, "s06")
	if !got.LockUntil.Equal(original.Add(time.Hour)) {
		t.Fatalf("deadline = %v", got.LockUntil)
	}
	// Setting earlier fails and changes nothing.
	if err := e.SetLock(ctx, "s06", original); err != ErrLockShortening {
		t.Fatalf("shorten err = %v, want ErrLockShortening", err)
	}
	got, _ = store.Get(ctx, "s06")
	if !got.LockUntil.Equal(original.Add(time.Hour)) {
		t.Fatal("shortening attempt must not change the deadline")
	}
	// Equal deadline is also shortening (no extension).
	if err := e.SetLock(ctx, "s06", original.Add(time.Hour)); err != ErrLockShortening {
		t.Fatalf("equal deadline err = %v, want ErrLockShortening", err)
	}
	// Zero time cannot remove the lock.
	if err := e.SetLock(ctx, "s06", time.Time{}); err != ErrLockShortening {
		t.Fatalf("unlock err = %v, want ErrLockShortening", err)
	}
	// A previously unlocked snapshot can be locked for the first time.
	if err := e.SetLock(ctx, "s13", original); err != nil {
		t.Fatalf("initial lock: %v", err)
	}
	// Unknown ID.
	if err := e.SetLock(ctx, "nope", original); err != ErrNotFound {
		t.Fatalf("missing id err = %v, want ErrNotFound", err)
	}
}

// TestDeleteHonorsLock.
func TestDeleteHonorsLock(t *testing.T) {
	store := NewMemoryStore(fixtureSnapshots()...)
	ctx := context.Background()

	// Locked snapshot: ErrLocked.
	locked, _ := newTestEngine(t, store, NewFakeClock(planNow), sampleConfig)
	if err := locked.Delete(ctx, "s06"); err != ErrLocked {
		t.Fatalf("delete locked err = %v, want ErrLocked", err)
	}
	if _, err := store.Get(ctx, "s06"); err != nil {
		t.Fatal("locked snapshot must still exist")
	}

	// Expired lock (deadline == now): deletion proceeds.
	expiredStore := NewMemoryStore(fixtureSnapshots()...)
	snap, _ := expiredStore.Get(ctx, "s06")
	snap.LockUntil = planNow
	expiredStore.Put(snap)
	expired, _ := newTestEngine(t, expiredStore, NewFakeClock(planNow), sampleConfig)
	if err := expired.Delete(ctx, "s06"); err != nil {
		t.Fatalf("delete at expiry: %v", err)
	}
	if _, err := expiredStore.Get(ctx, "s06"); err != ErrNotFound {
		t.Fatalf("expired snapshot must be gone, err=%v", err)
	}

	// Deleting an already deleted ID is not an error (idempotent recovery).
	if err := expired.Delete(ctx, "s06"); err != nil {
		t.Fatalf("idempotent delete: %v", err)
	}
}

// failingStore fails Delete for configured IDs, used to simulate a crash
// between journaling and completing the deletions.
type failingStore struct {
	*MemoryStore
	failOn map[string]bool
	calls  []string
}

func (f *failingStore) Delete(ctx context.Context, id string) error {
	f.calls = append(f.calls, id)
	if f.failOn[id] {
		return os.ErrPermission
	}
	return f.MemoryStore.Delete(ctx, id)
}

// TestApplyCrashRecovery: when the backend fails halfway, the journal holds
// every announced ID; reopening with a healthy store finishes the batch.
func TestApplyCrashRecovery(t *testing.T) {
	dir := t.TempDir()
	journalPath := filepath.Join(dir, "journal.log")
	clock := NewFakeClock(planNow)

	failing := &failingStore{
		MemoryStore: NewMemoryStore(fixtureSnapshots()...),
		failOn:      map[string]bool{"s03": true},
	}
	j, err := OpenJournal(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	e, err := NewEngine(failing, j, clock, sampleConfig)
	if err != nil {
		t.Fatal(err)
	}
	_, applyErr := e.Apply(context.Background(), policy1(), mustList(t, failing))
	if applyErr == nil {
		t.Fatal("expected Apply to surface the backend failure")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}

	// The journal must contain all six announced deletions.
	data, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	content := string(data)
	for _, id := range []string{"s01", "s02", "s03", "s04", "s08", "s09"} {
		if !strings.Contains(content, `"id":"`+id+`"`) {
			t.Errorf("journal missing %s; content=%s", id, content)
		}
	}
	// Logs never carry file paths: only IDs, sources and op codes.
	if strings.Contains(strings.ToLower(content), "/var/") ||
		strings.Contains(strings.ToLower(content), ".bak") {
		t.Errorf("journal must not contain file paths: %s", content)
	}

	// Reopen with a healthy store: all journaled deletions finish, and the
	// already-deleted IDs among them do not cause errors.
	healthy := NewMemoryStore(fixtureSnapshots()...)
	j2, err := OpenJournal(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	e2, err := NewEngine(healthy, j2, clock, sampleConfig)
	if err != nil {
		t.Fatalf("recovery: %v", err)
	}
	t.Cleanup(func() { _ = e2.Close() })

	survivors := mustList(t, healthy)
	if len(survivors) != 7 {
		t.Fatalf("survivors after recovery = %d, want 7", len(survivors))
	}
	for _, id := range []string{"s01", "s02", "s03", "s04", "s08", "s09"} {
		if _, err := healthy.Get(context.Background(), id); err != ErrNotFound {
			t.Errorf("%s should be gone after recovery", id)
		}
	}
	// Journal was reset after the successful replay.
	if info, err := os.Stat(journalPath); err != nil || info.Size() != 0 {
		t.Fatalf("journal not reset after recovery: size info=%v err=%v", info, err)
	}
}

// TestJournalReplayIsIdempotent: reopening twice with the same journal never
// errors even though the IDs are already gone.
func TestJournalReplayIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	journalPath := filepath.Join(dir, "journal.log")

	store := NewMemoryStore(fixtureSnapshots()...)
	j, err := OpenJournal(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.AppendDelete("s01", "db"); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 2; i++ {
		jr, err := OpenJournal(journalPath)
		if err != nil {
			t.Fatal(err)
		}
		e, err := NewEngine(store, jr, NewFakeClock(planNow), sampleConfig)
		if err != nil {
			t.Fatalf("reopen %d: %v", i, err)
		}
		if i == 0 {
			if _, err := store.Get(context.Background(), "s01"); err != ErrNotFound {
				t.Fatal("first reopen must delete s01")
			}
		}
		if err := e.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// TestApplyMultipleSources: quotas stay independent through the engine path.
func TestApplyMultipleSources(t *testing.T) {
	snaps := []Snapshot{
		{ID: "a1", Source: "a", TakenAt: utc("2026-03-09T00:00:00Z")},
		{ID: "a2", Source: "a", TakenAt: utc("2026-03-08T00:00:00Z")},
		{ID: "b1", Source: "b", TakenAt: utc("2026-03-09T00:00:00Z")},
		{ID: "b2", Source: "b", TakenAt: utc("2026-03-08T00:00:00Z")},
	}
	store := NewMemoryStore(snaps...)
	e, _ := newTestEngine(t, store, NewFakeClock(utc("2026-03-10T00:00:00Z")),
		Config{Offset: 0})
	report, err := e.Apply(context.Background(), Policy{LastN: 1}, snaps)
	if err != nil {
		t.Fatal(err)
	}
	assertSetEquals(t, sliceSet(report.Deleted), []string{"a2", "b2"}, "deleted")
}

func mustList(t *testing.T, s Store) []Snapshot {
	t.Helper()
	out, err := s.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return out
}

func sliceSet(ids []string) map[string]bool {
	out := map[string]bool{}
	for _, id := range ids {
		out[id] = true
	}
	return out
}

func containsReason(rs []Reason, want Reason) bool {
	for _, r := range rs {
		if r == want {
			return true
		}
	}
	return false
}
