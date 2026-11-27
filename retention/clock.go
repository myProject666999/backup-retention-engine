package retention

import "time"

// Clock provides the current time. Production code uses SystemClock; tests
// inject FakeClock so that planning and applying are deterministic.
type Clock interface {
	Now() time.Time
}

// SystemClock returns the real wall-clock time.
type SystemClock struct{}

// Now implements Clock.
func (SystemClock) Now() time.Time { return time.Now() }

// FakeClock is a manually controlled Clock for tests and offline demos.
// Its methods are safe for concurrent use.
type FakeClock struct {
	t time.Time
}

// NewFakeClock returns a FakeClock frozen at t.
func NewFakeClock(t time.Time) *FakeClock { return &FakeClock{t: t} }

// Now implements Clock.
func (c *FakeClock) Now() time.Time { return c.t }

// Set moves the clock to t.
func (c *FakeClock) Set(t time.Time) { c.t = t }

// Advance moves the clock forward by d.
func (c *FakeClock) Advance(d time.Duration) { c.t = c.t.Add(d) }
