package retention

import (
	"context"
	"sort"
	"sync"
	"time"
)

// Store is the snapshot storage backend. Implementations must be safe for
// concurrent use.
type Store interface {
	// List returns every known snapshot, in any order.
	List(ctx context.Context) ([]Snapshot, error)
	// Delete removes the snapshot with the given ID. Deleting an ID that no
	// longer exists is not an error: the operation must be idempotent so that
	// crash recovery can finish previously journaled deletions.
	Delete(ctx context.Context, id string) error
	// SetLockUntil replaces the lock deadline of snapshot id. It returns
	// ErrNotFound when no such snapshot exists.
	SetLockUntil(ctx context.Context, id string, until time.Time) error
	// Get returns one snapshot. It returns ErrNotFound when absent.
	Get(ctx context.Context, id string) (Snapshot, error)
}

// MemoryStore is an in-memory Store, useful for tests, offline demos and
// embedders that keep their catalog elsewhere.
type MemoryStore struct {
	mu sync.RWMutex
	m  map[string]Snapshot
}

// NewMemoryStore creates a MemoryStore preloaded with snapshots.
func NewMemoryStore(snapshots ...Snapshot) *MemoryStore {
	s := &MemoryStore{m: make(map[string]Snapshot, len(snapshots))}
	for _, snap := range snapshots {
		s.m[snap.ID] = snap
	}
	return s
}

// List implements Store.
func (s *MemoryStore) List(context.Context) ([]Snapshot, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Snapshot, 0, len(s.m))
	for _, snap := range s.m {
		out = append(out, snap)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Delete implements Store. It is idempotent.
func (s *MemoryStore) Delete(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, id)
	return nil
}

// SetLockUntil implements Store.
func (s *MemoryStore) SetLockUntil(_ context.Context, id string, until time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap, ok := s.m[id]
	if !ok {
		return ErrNotFound
	}
	snap.LockUntil = until
	s.m[id] = snap
	return nil
}

// Get implements Store.
func (s *MemoryStore) Get(_ context.Context, id string) (Snapshot, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	snap, ok := s.m[id]
	if !ok {
		return Snapshot{}, ErrNotFound
	}
	return snap, nil
}

// Put inserts or replaces a snapshot. It exists for tests and demos that need
// to model snapshots changing between Plan and Apply.
func (s *MemoryStore) Put(snap Snapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[snap.ID] = snap
}
