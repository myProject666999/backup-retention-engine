package retention

import (
	"context"
	"time"
)

// SkippedSnapshot explains why a snapshot that an earlier plan had condemned
// was not deleted during Apply because its state changed after planning.
type SkippedSnapshot struct {
	SnapshotID string
	Source     string
	// Reasons are the protection reasons observed at apply time.
	Reasons []Reason
}

// ApplyReport summarizes one Apply run.
type ApplyReport struct {
	// Deleted lists the IDs actually deleted (including those finished during
	// journal replay after a crash).
	Deleted []string
	// Skipped lists condemned snapshots that were protected again before the
	// deletion ran (a lock extended or a keep tag added after planning).
	Skipped []SkippedSnapshot
}

// Engine ties a Store, a Journal, a Clock and a Config together. It is the
// stateful entry point; Plan itself stays a pure function.
type Engine struct {
	store   Store
	journal *Journal
	clock   Clock
	cfg     Config
}

// NewEngine creates an engine and finishes any deletions found in the journal
// left behind by a crashed run. Replayed deletions are idempotent: deleting an
// ID that is already gone does not error. On success the journal is reset.
func NewEngine(store Store, journal *Journal, clock Clock, cfg Config) (*Engine, error) {
	e := &Engine{store: store, journal: journal, clock: clock, cfg: cfg}
	if err := e.recoverPending(context.Background()); err != nil {
		return nil, err
	}
	return e, nil
}

// recoverPending carries out every record still held by the journal.
func (e *Engine) recoverPending(ctx context.Context) error {
	records, err := e.journal.Replay()
	if err != nil {
		return err
	}
	for _, rec := range records {
		if err := e.store.Delete(ctx, rec.ID); err != nil {
			return err // journal stays intact; the next reopen retries
		}
	}
	if len(records) > 0 {
		if err := e.journal.Reset(); err != nil {
			return err
		}
	}
	return nil
}

// Apply re-plans at the execution instant and carries out the deletion
// decisions. Locks and tags are rechecked against the store at apply time, so
// a snapshot whose lock was extended after the original plan is skipped and
// reported rather than deleted from a stale plan.
//
// Every deletion is journaled before any of them runs, so a crash followed by
// NewEngine finishes the whole batch. Re-applying with unchanged inputs is a
// no-op: once the condemned snapshots are gone, re-planning yields nothing to
// delete.
func (e *Engine) Apply(ctx context.Context, policy Policy, snapshots []Snapshot) (ApplyReport, error) {
	report := ApplyReport{Deleted: []string{}, Skipped: []SkippedSnapshot{}}

	now := e.clock.Now()
	plan, err := Plan(now, snapshots, policy, e.cfg)
	if err != nil {
		// ErrEmptyPolicy / ErrInvalidPolicy: nothing is deleted.
		return report, err
	}
	deletions := plan.Deletions()
	if len(deletions) == 0 {
		return report, nil
	}

	// Phase 1: recheck each condemned snapshot at the execution instant and
	// journal every still-deletable ID before touching the store.
	type pending struct{ id, source string }
	var todo []pending
	for _, d := range deletions {
		snap, err := e.store.Get(ctx, d.SnapshotID)
		if err != nil {
			if err == ErrNotFound {
				continue // already deleted by an earlier, recovered run
			}
			return report, err
		}
		if protected, reasons := isProtected(snap, now); protected {
			report.Skipped = append(report.Skipped, SkippedSnapshot{
				SnapshotID: snap.ID,
				Source:     snap.Source,
				Reasons:    reasons,
			})
			continue
		}
		if err := e.journal.AppendDelete(snap.ID, snap.Source); err != nil {
			return report, err
		}
		todo = append(todo, pending{id: snap.ID, source: snap.Source})
	}

	// Phase 2: execute the journaled deletions. A failure leaves the journal
	// intact; the next NewEngine finishes the rest.
	for _, p := range todo {
		if err := e.store.Delete(ctx, p.id); err != nil {
			return report, err
		}
		report.Deleted = append(report.Deleted, p.id)
	}
	if err := e.journal.Reset(); err != nil {
		return report, err
	}
	return report, nil
}

// SetLock extends the lock deadline of snapshot id. Locks can only be
// extended: moving the deadline earlier, setting the zero time, or otherwise
// shortening it returns ErrLockShortening and changes nothing. Locks cannot be
// removed through this API.
func (e *Engine) SetLock(ctx context.Context, id string, until time.Time) error {
	snap, err := e.store.Get(ctx, id)
	if err != nil {
		return err
	}
	if !snap.LockUntil.IsZero() && !until.After(snap.LockUntil) {
		return ErrLockShortening
	}
	return e.store.SetLockUntil(ctx, id, until)
}

// Delete removes one snapshot directly, honoring its lock. It returns
// ErrLocked when the lock deadline is still after the current time; a deadline
// equal to the current time is expired and the deletion proceeds. Deleting an
// already deleted ID is not an error, to keep crash recovery idempotent.
func (e *Engine) Delete(ctx context.Context, id string) error {
	snap, err := e.store.Get(ctx, id)
	if err != nil {
		if err == ErrNotFound {
			return nil
		}
		return err
	}
	if protected, _ := isProtected(snap, e.clock.Now()); protected {
		return ErrLocked
	}
	if err := e.journal.AppendDelete(snap.ID, snap.Source); err != nil {
		return err
	}
	if err := e.store.Delete(ctx, id); err != nil {
		return err
	}
	return e.journal.Reset()
}

// Close releases the journal.
func (e *Engine) Close() error { return e.journal.Close() }
