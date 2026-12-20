package agent

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/vaduc079/local-agent-kit/internal/agent/domain"
	"github.com/vaduc079/local-agent-kit/internal/shared"
)

type scriptItem struct {
	obs   *shared.Observation
	delay time.Duration
}

type watchScript struct {
	items     []scriptItem
	endErr    error // non-nil -> return error after items
	cleanEOF  bool  // true -> return (zero, false, nil) after items
	watchErr  error // if non-nil, Runtime.Watch itself fails immediately
	holdOpen  bool  // block until ctx.Done after items
	closeHook func()
}

type scriptedStream struct {
	clock  shared.Clock
	script watchScript
	idx    int

	mu     sync.Mutex
	closed bool
}

func (s *scriptedStream) Next(ctx context.Context) (shared.Observation, bool, error) {
	for s.idx < len(s.script.items) {
		item := s.script.items[s.idx]
		s.idx++
		if item.delay > 0 {
			if err := s.clock.Sleep(ctx, item.delay); err != nil {
				return shared.Observation{}, false, err
			}
		}
		if item.obs != nil {
			return *item.obs, true, nil
		}
	}
	if s.script.endErr != nil {
		return shared.Observation{}, false, s.script.endErr
	}
	if s.script.cleanEOF {
		return shared.Observation{}, false, nil
	}
	if s.script.holdOpen {
		<-ctx.Done()
		return shared.Observation{}, false, ctx.Err()
	}
	return shared.Observation{}, false, nil
}

func (s *scriptedStream) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	if s.script.closeHook != nil {
		s.script.closeHook()
	}
	return nil
}

func (s *scriptedStream) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

type scriptedWatchRuntime struct {
	fakeRuntime
	clock   shared.Clock
	scripts []watchScript

	mu      sync.Mutex
	callIdx int
	streams []*scriptedStream
}

func (r *scriptedWatchRuntime) Watch(_ context.Context, _ string) (WatchStream, error) {
	r.mu.Lock()
	idx := r.callIdx
	if idx >= len(r.scripts) {
		idx = len(r.scripts) - 1
	}
	r.callIdx++
	sc := r.scripts[idx]
	if sc.watchErr != nil {
		r.mu.Unlock()
		return nil, sc.watchErr
	}
	st := &scriptedStream{clock: r.clock, script: sc}
	r.streams = append(r.streams, st)
	r.mu.Unlock()
	return st, nil
}

func (r *scriptedWatchRuntime) assertAllClosed(t *testing.T) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, st := range r.streams {
		if !st.isClosed() {
			t.Errorf("watch stream %d was not closed", i)
		}
	}
}

func (r *scriptedWatchRuntime) watchCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.callIdx
}

func obsSnapshot(records ...shared.RexRecord) scriptItem {
	obs := shared.Observation{
		Type:    shared.ObsSnapshot,
		Records: records,
		Child:   map[string]any{"pid": 1},
	}
	return scriptItem{obs: &obs}
}

func obsStatus(id, state, updatedAt string, kind *string) scriptItem {
	obs := shared.Observation{
		Type: shared.ObsStatus,
		ID:   id,
		Record: &shared.RexRecord{
			State:     state,
			Kind:      kind,
			UpdatedAt: updatedAt,
		},
	}
	return scriptItem{obs: &obs}
}

func obsExited(code *int) scriptItem {
	obs := shared.Observation{Type: shared.ObsExited, ExitCode: code}
	return scriptItem{obs: &obs}
}

func obsError(code, msg string) scriptItem {
	obs := shared.Observation{Type: shared.ObsError, Code: code, Message: msg}
	return scriptItem{obs: &obs}
}

func obsDelay(d time.Duration) scriptItem {
	return scriptItem{delay: d}
}

func ts(n int) string {
	return "2026-11-29T10:00:0" + string(rune('0'+n)) + ".000000Z"
}

func mustParseTS(t *testing.T, s string) *int64 {
	t.Helper()
	us, err := shared.ParseTimestamp(s)
	if err != nil {
		t.Fatalf("ParseTimestamp(%q): %v", s, err)
	}
	return &us
}

func TestWaitWakeAndWorkingAt(t *testing.T) {
	unavailable := domain.NewError(domain.ErrRuntimeUnavailable, "rex is not reachable", domain.RuntimeUnavailableSteps()...)
	failed := domain.NewError(domain.ErrRuntimeError, "rex failed")

	t.Run("wakes from snapshot with clock as cursor", func(t *testing.T) {
		clk := shared.NewFakeClock(time.Date(2026, 11, 29, 10, 0, 30, 0, time.UTC))
		rt := &scriptedWatchRuntime{
			clock: clk,
			scripts: []watchScript{{
				items:    []scriptItem{obsSnapshot(shared.RexRecord{State: "done", UpdatedAt: ts(3)})},
				holdOpen: true,
			}},
		}
		res, err := NewService(rt, nil, clk, nil).Wait(context.Background(), domain.WaitInput{ID: "block:B"})
		if err != nil {
			t.Fatalf("Wait: %v", err)
		}
		rt.assertAllClosed(t)
		if res.Status != domain.WaitWoke || *res.Reason != domain.ReasonDone || *res.StateAt != ts(3) || *res.Since != "2026-11-29T10:00:30.000000Z" {
			t.Fatalf("unexpected res: %+v", res)
		}
	})

	t.Run("wakes on child blocked in working -> blocked -> working burst with event cursor", func(t *testing.T) {
		clk := shared.NewFakeClock(time.Date(2026, 11, 29, 10, 0, 30, 0, time.UTC))
		rt := &scriptedWatchRuntime{
			clock: clk,
			scripts: []watchScript{{
				items: []scriptItem{
					obsSnapshot(shared.RexRecord{State: "idle", UpdatedAt: ts(0)}),
					obsStatus("", "working", ts(1), nil),
					obsStatus("c1", "blocked", ts(2), strPtr("permission")),
					obsStatus("", "working", ts(3), nil),
				},
				holdOpen: true,
			}},
		}
		res, err := NewService(rt, nil, clk, nil).Wait(context.Background(), domain.WaitInput{ID: "block:B"})
		if err != nil {
			t.Fatalf("Wait: %v", err)
		}
		rt.assertAllClosed(t)
		if res.Status != domain.WaitWoke || *res.Reason != domain.ReasonBlocked || *res.Kind != domain.BlockedPermission || *res.StateAt != ts(2) || *res.Since != ts(2) {
			t.Fatalf("unexpected res: %+v", res)
		}
	})

	t.Run("wakes on exited event with clock cursor and nil state_at", func(t *testing.T) {
		clk := shared.NewFakeClock(time.Date(2026, 11, 29, 10, 0, 30, 0, time.UTC))
		rt := &scriptedWatchRuntime{
			clock: clk,
			scripts: []watchScript{{
				items: []scriptItem{
					obsSnapshot(shared.RexRecord{State: "working", UpdatedAt: ts(1)}),
					obsExited(intPtr(7)),
				},
				holdOpen: true,
			}},
		}
		res, err := NewService(rt, nil, clk, nil).Wait(context.Background(), domain.WaitInput{ID: "block:B"})
		if err != nil {
			t.Fatalf("Wait: %v", err)
		}
		rt.assertAllClosed(t)
		if res.Status != domain.WaitWoke || *res.Reason != domain.ReasonExited || res.StateAt != nil || *res.ExitCode != 7 || *res.Since != "2026-11-29T10:00:30.000000Z" {
			t.Fatalf("unexpected res: %+v", res)
		}
	})

	t.Run("wakes on event older than snapshot when newer than since", func(t *testing.T) {
		clk := shared.NewFakeClock(time.Date(2026, 11, 29, 10, 0, 30, 0, time.UTC))
		rt := &scriptedWatchRuntime{
			clock: clk,
			scripts: []watchScript{{
				items: []scriptItem{
					obsSnapshot(shared.RexRecord{State: "working", UpdatedAt: ts(3)}),
					obsStatus("", "done", ts(2), nil),
				},
				holdOpen: true,
			}},
		}
		res, err := NewService(rt, nil, clk, nil).Wait(context.Background(), domain.WaitInput{
			ID:    "block:B",
			Since: mustParseTS(t, ts(1)),
		})
		if err != nil {
			t.Fatalf("Wait: %v", err)
		}
		rt.assertAllClosed(t)
		if res.Status != domain.WaitWoke || *res.Reason != domain.ReasonDone || *res.StateAt != ts(2) || *res.Since != ts(2) {
			t.Fatalf("unexpected res: %+v", res)
		}
	})

	t.Run("workingAt persists across restarts and never decreases", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			rt := &scriptedWatchRuntime{
				clock: shared.SystemClock{},
				scripts: []watchScript{
					{items: []scriptItem{obsSnapshot(shared.RexRecord{State: "working", UpdatedAt: ts(3)})}, endErr: failed},
					{
						items: []scriptItem{
							obsSnapshot(shared.RexRecord{State: "working", UpdatedAt: ts(1)}),
							obsStatus("", "idle", ts(2), nil),
							obsStatus("", "idle", ts(4), nil),
						},
						holdOpen: true,
					},
				},
			}
			res, err := NewService(rt, nil, shared.SystemClock{}, nil).Wait(context.Background(), domain.WaitInput{ID: "block:B"})
			if err != nil {
				t.Fatalf("Wait: %v", err)
			}
			rt.assertAllClosed(t)
			if res.Status != domain.WaitWoke || *res.Reason != domain.ReasonAborted || *res.StateAt != ts(4) || *res.Since != ts(4) {
				t.Fatalf("unexpected res: %+v", res)
			}
		})
	})

	t.Run("raises workingAt from root working snapshot masked by newer child blocked", func(t *testing.T) {
		clk := shared.NewFakeClock(time.Date(2026, 11, 29, 10, 0, 30, 0, time.UTC))
		rt := &scriptedWatchRuntime{
			clock: clk,
			scripts: []watchScript{{
				items: []scriptItem{
					obsSnapshot(
						shared.RexRecord{State: "working", UpdatedAt: ts(2)},
						shared.RexRecord{ID: "c1", State: "blocked", Kind: strPtr("permission"), UpdatedAt: ts(3)},
					),
					obsStatus("", "idle", ts(4), nil),
				},
				holdOpen: true,
			}},
		}
		res, err := NewService(rt, nil, clk, nil).Wait(context.Background(), domain.WaitInput{
			ID:    "block:B",
			Since: mustParseTS(t, ts(3)),
		})
		if err != nil {
			t.Fatalf("Wait: %v", err)
		}
		rt.assertAllClosed(t)
		if res.Status != domain.WaitWoke || *res.Reason != domain.ReasonAborted || *res.StateAt != ts(4) {
			t.Fatalf("unexpected res: %+v", res)
		}
	})

	t.Run("NOT_FOUND from Watch wakes closed", func(t *testing.T) {
		clk := shared.NewFakeClock(time.Date(2026, 11, 29, 10, 0, 30, 0, time.UTC))
		rt := &scriptedWatchRuntime{
			clock: clk,
			scripts: []watchScript{{
				watchErr: domain.NewError(domain.ErrNotFound, "no such block"),
			}},
		}
		res, err := NewService(rt, nil, clk, nil).Wait(context.Background(), domain.WaitInput{ID: "block:B"})
		if err != nil {
			t.Fatalf("Wait: %v", err)
		}
		if res.Status != domain.WaitWoke || *res.Reason != domain.ReasonClosed || res.StateAt != nil || *res.Since != "2026-11-29T10:00:30.000000Z" {
			t.Fatalf("unexpected res: %+v", res)
		}
	})

	t.Run("outage budget with SystemClock under synctest", func(t *testing.T) {
		t.Run("exit 4 exhausts budget at 30s with RUNTIME_UNAVAILABLE", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				rt := &scriptedWatchRuntime{
					clock: shared.SystemClock{},
					scripts: []watchScript{{
						items:  []scriptItem{obsSnapshot(shared.RexRecord{State: "working", UpdatedAt: ts(1)})},
						endErr: unavailable,
					}},
				}
				_, err := NewService(rt, nil, shared.SystemClock{}, nil).Wait(context.Background(), domain.WaitInput{
					ID:      "block:B",
					Timeout: domain.DefaultWaitTimeoutMs,
				})
				var ae *domain.AgentError
				if !errors.As(err, &ae) || ae.Code != domain.ErrRuntimeUnavailable {
					t.Fatalf("got err = %v, want RUNTIME_UNAVAILABLE", err)
				}
				if elapsed := time.Since(start); elapsed != 30*time.Second {
					t.Errorf("elapsed = %v, want 30s", elapsed)
				}
				if rt.watchCount() <= 1 {
					t.Errorf("watchCount = %d, want > 1", rt.watchCount())
				}
				rt.assertAllClosed(t)
			})
		})

		t.Run("watch staying up 30s resets outage budget", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rt := &scriptedWatchRuntime{
					clock: shared.SystemClock{},
					scripts: []watchScript{
						{endErr: failed},
						{items: []scriptItem{obsSnapshot(shared.RexRecord{State: "working", UpdatedAt: ts(1)}), obsDelay(30 * time.Second)}, endErr: failed},
						{items: []scriptItem{obsSnapshot(shared.RexRecord{State: "done", UpdatedAt: ts(2)})}, holdOpen: true},
					},
				}
				res, err := NewService(rt, nil, shared.SystemClock{}, nil).Wait(context.Background(), domain.WaitInput{ID: "block:B"})
				if err != nil {
					t.Fatalf("Wait: %v", err)
				}
				rt.assertAllClosed(t)
				if res.Status != domain.WaitWoke || *res.Reason != domain.ReasonDone {
					t.Fatalf("unexpected res: %+v", res)
				}
			})
		})

		t.Run("watch staying up only 29s does not reset outage budget", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rt := &scriptedWatchRuntime{
					clock: shared.SystemClock{},
					scripts: []watchScript{
						{endErr: failed},
						{items: []scriptItem{obsSnapshot(shared.RexRecord{State: "working", UpdatedAt: ts(1)}), obsDelay(29 * time.Second)}, endErr: failed},
						{items: []scriptItem{obsSnapshot(shared.RexRecord{State: "done", UpdatedAt: ts(2)})}, holdOpen: true},
					},
				}
				_, err := NewService(rt, nil, shared.SystemClock{}, nil).Wait(context.Background(), domain.WaitInput{ID: "block:B"})
				var ae *domain.AgentError
				if !errors.As(err, &ae) || ae.Code != domain.ErrRuntimeError {
					t.Fatalf("got err = %v, want RUNTIME_ERROR", err)
				}
				if rt.watchCount() != 2 {
					t.Errorf("watchCount = %d, want 2", rt.watchCount())
				}
				rt.assertAllClosed(t)
			})
		})

		t.Run("error observation line and clean EOF count as outages", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rtErr := &scriptedWatchRuntime{
					clock:   shared.SystemClock{},
					scripts: []watchScript{{items: []scriptItem{obsError("x", "boom")}, holdOpen: true}},
				}
				_, err := NewService(rtErr, nil, shared.SystemClock{}, nil).Wait(context.Background(), domain.WaitInput{ID: "block:B"})
				var ae *domain.AgentError
				if !errors.As(err, &ae) || ae.Code != domain.ErrRuntimeError || ae.Message != "boom" {
					t.Fatalf("error line: got err = %v", err)
				}
				rtErr.assertAllClosed(t)

				rtEOF := &scriptedWatchRuntime{
					clock: shared.SystemClock{},
					scripts: []watchScript{{
						items:    []scriptItem{obsSnapshot(shared.RexRecord{State: "working", UpdatedAt: ts(1)})},
						cleanEOF: true,
					}},
				}
				_, err = NewService(rtEOF, nil, shared.SystemClock{}, nil).Wait(context.Background(), domain.WaitInput{ID: "block:B"})
				if !errors.As(err, &ae) || ae.Code != domain.ErrRuntimeError {
					t.Fatalf("clean EOF: got err = %v", err)
				}
				rtEOF.assertAllClosed(t)
			})
		})

		t.Run("silent open stream times out at deadline and echoes latest snapshot + canonical since", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				rt := &scriptedWatchRuntime{
					clock: shared.SystemClock{},
					scripts: []watchScript{
						{items: []scriptItem{obsSnapshot(shared.RexRecord{State: "working", UpdatedAt: ts(1)})}, endErr: failed},
						{items: []scriptItem{obsSnapshot(shared.RexRecord{State: "working", UpdatedAt: ts(2)})}, holdOpen: true},
					},
				}
				sinceUS, err := shared.ParseTimestamp("2026-11-29T18:00:00.5+08:00")
				if err != nil {
					t.Fatal(err)
				}
				res, err := NewService(rt, nil, shared.SystemClock{}, nil).Wait(context.Background(), domain.WaitInput{
					ID:      "block:B",
					Since:   &sinceUS,
					Timeout: 10_000,
				})
				if err != nil {
					t.Fatalf("Wait: %v", err)
				}
				rt.assertAllClosed(t)
				if elapsed := time.Since(start); elapsed != 10*time.Second {
					t.Errorf("elapsed = %v, want 10s", elapsed)
				}
				if res.Status != domain.WaitTimedOut || res.Reason != nil || *res.State != domain.StateWorking || *res.StateAt != ts(2) || *res.Since != "2026-11-29T10:00:00.500000Z" {
					t.Fatalf("unexpected timed_out res: %+v", res)
				}
			})
		})
	})

	t.Run("monotonic clocks with FakeClock: wall-clock rewind does not extend budget, budget ending at deadline returns timed_out", func(t *testing.T) {
		runRewindCase := func(timeoutMs int64) (WaitResult, error) {
			clk := shared.NewFakeClock(time.Date(2026, 11, 29, 10, 0, 30, 0, time.UTC))
			rt := &scriptedWatchRuntime{
				clock:   clk,
				scripts: []watchScript{{endErr: unavailable}},
			}
			type outcome struct {
				res WaitResult
				err error
			}
			done := make(chan outcome, 1)
			go func() {
				r, e := NewService(rt, nil, clk, nil).Wait(context.Background(), domain.WaitInput{
					ID:      "block:B",
					Timeout: timeoutMs,
				})
				done <- outcome{r, e}
			}()

			// Wait for both deadline watcher and first retry sleep (2 sleepers).
			if !clk.WaitForWaiters(2, time.Second) {
				t.Fatal("timed out waiting for sleepers")
			}
			clk.RewindWall(10 * time.Second)

			// Step 29 seconds: must NOT finish yet.
			for range 29 {
				clk.Advance(time.Second)
				if !clk.WaitForWaiters(2, time.Second) {
					t.Fatal("wait ended before 30s")
				}
			}
			select {
			case out := <-done:
				t.Fatalf("wait ended too early at 29s: %+v", out)
			default:
			}

			// 30th second finishes it.
			clk.Advance(time.Second)
			out := <-done
			rt.assertAllClosed(t)
			return out.res, out.err
		}

		// With 2h timeout, outage budget exhausts at 30s -> RUNTIME_UNAVAILABLE (not extended by 10s rewind).
		_, err := runRewindCase(domain.DefaultWaitTimeoutMs)
		var ae *domain.AgentError
		if !errors.As(err, &ae) || ae.Code != domain.ErrRuntimeUnavailable {
			t.Fatalf("2h timeout + rewind: got err = %v, want RUNTIME_UNAVAILABLE", err)
		}

		// With 30s timeout, budget ends at now >= deadlineAt -> timed_out (NOT error!).
		res, err := runRewindCase(30_000)
		if err != nil {
			t.Fatalf("30s timeout + rewind: got err = %v, want timed_out", err)
		}
		if res.Status != domain.WaitTimedOut {
			t.Fatalf("30s timeout + rewind: status = %s, want timed_out", res.Status)
		}
	})
}
