package shared

import (
	"context"
	"testing"
	"time"
)

func TestSystemClockNowUTCTruncatesToMillis(t *testing.T) {
	now := SystemClock{}.NowUTC()
	if now%1000 != 0 {
		t.Errorf("SystemClock.NowUTC() = %d, expected multiple of 1000", now)
	}
}

func TestFakeClock(t *testing.T) {
	start := time.Date(2026, 11, 28, 1, 15, 2, 120_999_000, time.UTC)
	clk := NewFakeClock(start)

	if got, want := FormatTimestamp(clk.NowUTC()), "2026-11-28T01:15:02.120000Z"; got != want {
		t.Fatalf("NowUTC = %q, want %q", got, want)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- clk.Sleep(ctx, 5*time.Second)
	}()

	if !clk.WaitForWaiters(1, time.Second) {
		t.Fatal("timed out waiting for sleeper")
	}

	// Rewinding wall clock must not wake monotonic sleeper or move monotonic time.
	clk.RewindWall(10 * time.Second)
	clk.Advance(4 * time.Second)
	select {
	case err := <-done:
		t.Fatalf("sleeper woke early: %v", err)
	default:
	}

	clk.Advance(1 * time.Second)
	if err := <-done; err != nil {
		t.Fatalf("sleeper returned err: %v", err)
	}
}
