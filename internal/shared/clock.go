package shared

import (
	"context"
	"sync"
	"time"
)

// Clock abstracts wall time (for Rex cursors) and monotonic time (for deadlines and outage budgets).
type Clock interface {
	// NowUTC returns wall-clock UTC time truncated to milliseconds, expressed in microseconds
	// (matching TS nowMicros: Date.now() * 1000 -> ".xxx000Z").
	NowUTC() int64
	// MonotonicNow returns a monotonic instant for deadlines and outage budgets.
	MonotonicNow() time.Time
	// Sleep blocks until d elapses on the clock or ctx is canceled.
	Sleep(ctx context.Context, d time.Duration) error
}

// SystemClock uses the real OS wall and monotonic clocks.
type SystemClock struct{}

func (SystemClock) NowUTC() int64 {
	return time.Now().UnixMilli() * 1000
}

func (SystemClock) MonotonicNow() time.Time {
	return time.Now()
}

func (SystemClock) Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			return nil
		}
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type fakeWaiter struct {
	deadline time.Time
	ch       chan struct{}
}

// FakeClock is a deterministic Clock for unit tests. Wall time and monotonic time
// can be moved independently to test wall-clock rewinds against monotonic budgets.
type FakeClock struct {
	mu      sync.Mutex
	wall    time.Time
	mono    time.Time
	waiters []*fakeWaiter
	changed chan struct{}
}

func NewFakeClock(start time.Time) *FakeClock {
	u := start.UTC()
	return &FakeClock{
		wall:    u,
		mono:    u,
		changed: make(chan struct{}),
	}
}

func (c *FakeClock) NowUTC() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.wall.UnixMilli() * 1000
}

func (c *FakeClock) MonotonicNow() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.mono
}

func (c *FakeClock) Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			return nil
		}
	}

	c.mu.Lock()
	if ctx.Err() != nil {
		c.mu.Unlock()
		return ctx.Err()
	}
	w := &fakeWaiter{
		deadline: c.mono.Add(d),
		ch:       make(chan struct{}),
	}
	c.waiters = append(c.waiters, w)
	c.notifyChangedLocked()
	c.mu.Unlock()

	select {
	case <-w.ch:
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		for i, existing := range c.waiters {
			if existing == w {
				c.waiters = append(c.waiters[:i], c.waiters[i+1:]...)
				c.notifyChangedLocked()
				break
			}
		}
		c.mu.Unlock()
		return ctx.Err()
	}
}

// Advance moves both monotonic and wall clocks forward by d and wakes eligible sleepers.
func (c *FakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.mono = c.mono.Add(d)
	c.wall = c.wall.Add(d)
	c.wakeLocked()
	c.mu.Unlock()
}

// AdvanceMonotonic moves only the monotonic clock forward by d and wakes eligible sleepers.
func (c *FakeClock) AdvanceMonotonic(d time.Duration) {
	c.mu.Lock()
	c.mono = c.mono.Add(d)
	c.wakeLocked()
	c.mu.Unlock()
}

// SetWall sets the wall clock without touching the monotonic clock.
func (c *FakeClock) SetWall(t time.Time) {
	c.mu.Lock()
	c.wall = t.UTC()
	c.mu.Unlock()
}

// RewindWall moves only the wall clock backward by d without touching the monotonic clock.
func (c *FakeClock) RewindWall(d time.Duration) {
	c.mu.Lock()
	c.wall = c.wall.Add(-d)
	c.mu.Unlock()
}

// Waiters returns the number of goroutines currently blocked in Sleep.
func (c *FakeClock) Waiters() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.waiters)
}

// WaitForWaiters blocks until at least n sleepers are registered or timeout elapses.
func (c *FakeClock) WaitForWaiters(n int, timeout time.Duration) bool {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		c.mu.Lock()
		if len(c.waiters) >= n {
			c.mu.Unlock()
			return true
		}
		ch := c.changed
		c.mu.Unlock()

		select {
		case <-ch:
		case <-deadline.C:
			return false
		}
	}
}

func (c *FakeClock) wakeLocked() {
	kept := c.waiters[:0]
	wokeAny := false
	for _, w := range c.waiters {
		if !w.deadline.After(c.mono) {
			close(w.ch)
			wokeAny = true
		} else {
			kept = append(kept, w)
		}
	}
	c.waiters = kept
	if wokeAny {
		c.notifyChangedLocked()
	}
}

func (c *FakeClock) notifyChangedLocked() {
	close(c.changed)
	c.changed = make(chan struct{})
}
