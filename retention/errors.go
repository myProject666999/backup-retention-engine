// Package retention implements a grandfather-father-son (GFS) backup retention
// engine. It decides which backup snapshots to keep and which to delete from a
// fixed policy, and applies those decisions with crash-safe, journal-backed
// deletes.
//
// The package depends only on the Go standard library. Time zone handling uses
// fixed offsets only and never consults the system time zone database.
package retention

import "errors"

// Sentinel errors returned by the package.
var (
	// ErrInvalidPolicy is returned when a Policy contains a negative count.
	ErrInvalidPolicy = errors.New("retention: invalid policy: at least one count is negative")

	// ErrEmptyPolicy is returned when all five counts of a Policy are zero.
	// Such a policy would delete every unprotected snapshot and is refused so
	// that a misconfiguration cannot wipe a backup set.
	ErrEmptyPolicy = errors.New("retention: empty policy: all five counts are zero")

	// ErrLockShortening is returned when SetLock would move a lock deadline
	// to an earlier time. Locks can only be extended; they cannot be removed.
	ErrLockShortening = errors.New("retention: lock deadline can only be extended, not shortened or removed")

	// ErrLocked is returned when Delete is called for a snapshot whose lock
	// deadline is still in the future relative to the injected clock.
	ErrLocked = errors.New("retention: snapshot is locked until its lock deadline")

	// ErrNotFound is returned when a mutating operation targets a snapshot ID
	// that the store does not know.
	ErrNotFound = errors.New("retention: snapshot not found")
)
