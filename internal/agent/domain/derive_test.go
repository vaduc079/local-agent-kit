package domain

import (
	"testing"

	"github.com/vaduc079/local-agent-kit/internal/shared"
)

func mustUS(t *testing.T, s string) int64 {
	t.Helper()
	us, err := shared.ParseTimestamp(s)
	if err != nil {
		t.Fatalf("ParseTimestamp(%q): %v", s, err)
	}
	return us
}

func intPtr(n int) *int { return &n }

func snap(records []shared.RexRecord, child map[string]any, lastExit *shared.RexLastExit) Derived {
	return DeriveState(shared.RexRead{
		Snapshot: shared.RexSnapshot{
			Records:  records,
			Child:    child,
			LastExit: lastExit,
		},
	})
}

func liveSnap(records ...shared.RexRecord) Derived {
	return snap(records, map[string]any{"pid": 1}, nil)
}

func TestDeriveState(t *testing.T) {
	const t1 = "2026-11-28T01:00:00.000001Z"
	const t2 = "2026-11-28T01:00:00.000002Z"
	u1 := mustUS(t, t1)
	u2 := mustUS(t, t2)

	t.Run("gone -> closed with no time and nil root", func(t *testing.T) {
		d := DeriveState(shared.RexRead{Gone: true})
		if d.State != StateClosed || d.StateAt != nil || d.Root != nil {
			t.Fatalf("got %+v", d)
		}
	})

	t.Run("no child and last_exit -> exited; live child prevents exited", func(t *testing.T) {
		d := snap(
			[]shared.RexRecord{{State: "working", UpdatedAt: t1}},
			nil,
			&shared.RexLastExit{ExitCode: intPtr(3)},
		)
		if d.State != StateExited || d.StateAt != nil || d.Root != nil || d.ExitCode == nil || *d.ExitCode != 3 {
			t.Fatalf("got %+v", d)
		}

		// last_exit with nil ExitCode still exited, with nil ExitCode
		dNoCode := snap(nil, nil, &shared.RexLastExit{})
		if dNoCode.State != StateExited || dNoCode.ExitCode != nil {
			t.Fatalf("got %+v", dNoCode)
		}

		// Live child prevents exited even when last_exit is non-nil
		dLive := snap(nil, map[string]any{"pid": 1}, &shared.RexLastExit{ExitCode: intPtr(1)})
		if dLive.State != StateIdle {
			t.Fatalf("live child with last_exit: got %s, want idle", dLive.State)
		}
	})

	t.Run("root record state, kind filtering, unknown state -> idle", func(t *testing.T) {
		d := liveSnap(shared.RexRecord{ID: "", State: "working", UpdatedAt: t1})
		if d.State != StateWorking || d.StateAt == nil || *d.StateAt != u1 || d.Root == nil || d.Root.State != StateWorking || d.Root.At != u1 {
			t.Fatalf("got %+v", d)
		}

		dBlk := liveSnap(shared.RexRecord{State: "blocked", Kind: strPtr("permission"), UpdatedAt: t1})
		if dBlk.State != StateBlocked || dBlk.Kind == nil || *dBlk.Kind != BlockedPermission {
			t.Fatalf("got %+v", dBlk)
		}

		if d := liveSnap(shared.RexRecord{State: "blocked", Kind: strPtr("weird"), UpdatedAt: t1}); d.Kind != nil {
			t.Errorf("unknown kind should be dropped, got %v", *d.Kind)
		}
		if d := liveSnap(shared.RexRecord{State: "done", Kind: strPtr("permission"), UpdatedAt: t1}); d.Kind != nil {
			t.Errorf("kind on non-blocked should be dropped, got %v", *d.Kind)
		}

		dUnk := liveSnap(shared.RexRecord{State: "sleeping", UpdatedAt: t1})
		if dUnk.State != StateIdle || dUnk.StateAt == nil || *dUnk.StateAt != u1 || dUnk.Root == nil || dUnk.Root.State != StateIdle {
			t.Fatalf("unknown root state: got %+v", dUnk)
		}
	})

	t.Run("child eligibility and stale child error under newer root done", func(t *testing.T) {
		d := liveSnap(
			shared.RexRecord{State: "working", UpdatedAt: t1},
			shared.RexRecord{ID: "c1", State: "blocked", Kind: strPtr("question"), UpdatedAt: t2},
		)
		if d.State != StateBlocked || d.Kind == nil || *d.Kind != BlockedQuestion || *d.StateAt != u2 {
			t.Fatalf("got %+v", d)
		}
		// Root stays visible even when masked by newer child blocked
		if d.Root == nil || d.Root.State != StateWorking || d.Root.At != u1 {
			t.Fatalf("root view = %+v, want working@u1", d.Root)
		}

		dStale := liveSnap(
			shared.RexRecord{ID: "c1", State: "error", UpdatedAt: t1},
			shared.RexRecord{State: "done", UpdatedAt: t2},
		)
		if dStale.State != StateDone || *dStale.StateAt != u2 {
			t.Fatalf("stale child error: got %+v", dStale)
		}

		// Non-blocked/non-error children are ignored
		dIgnored := liveSnap(
			shared.RexRecord{ID: "c1", State: "working", UpdatedAt: t2},
			shared.RexRecord{ID: "c2", State: "done", UpdatedAt: t2},
			shared.RexRecord{ID: "c3", State: "idle", UpdatedAt: t2},
		)
		if dIgnored.State != StateIdle || dIgnored.StateAt != nil || dIgnored.Root != nil {
			t.Fatalf("ignored children: got %+v", dIgnored)
		}
	})

	t.Run("exact tie-break: child blocked (3) > child error (2) > root ANY (1) > ascending id", func(t *testing.T) {
		root := shared.RexRecord{State: "done", UpdatedAt: t1}
		rootBlk := shared.RexRecord{State: "blocked", Kind: strPtr("question"), UpdatedAt: t1}
		childErr := shared.RexRecord{ID: "c1", State: "error", UpdatedAt: t1}
		childBlk := shared.RexRecord{ID: "c2", State: "blocked", Kind: strPtr("auth"), UpdatedAt: t1}

		for _, perm := range [][]shared.RexRecord{
			{root, childErr, childBlk},
			{childBlk, childErr, root},
			{childErr, root, childBlk},
		} {
			d := liveSnap(perm...)
			if d.State != StateBlocked || d.Kind == nil || *d.Kind != BlockedAuth {
				t.Fatalf("perm tie failed: got %+v", d)
			}
		}

		// Root blocked loses to child blocked and child error!
		for _, perm := range [][]shared.RexRecord{{rootBlk, childErr}, {childErr, rootBlk}} {
			d := liveSnap(perm...)
			if d.State != StateError || d.Kind != nil {
				t.Fatalf("root blocked vs child error failed: got %+v", d)
			}
		}

		// Equal child blocked picks lexicographically lower id
		a := shared.RexRecord{ID: "a", State: "blocked", Kind: strPtr("question"), UpdatedAt: t1}
		b := shared.RexRecord{ID: "b", State: "blocked", Kind: strPtr("permission"), UpdatedAt: t1}
		for _, perm := range [][]shared.RexRecord{{a, b}, {b, a}} {
			d := liveSnap(perm...)
			if d.Kind == nil || *d.Kind != BlockedQuestion {
				t.Fatalf("ascending id tie failed: got %+v", d)
			}
		}
	})

	t.Run("compares instants across offsets and fractional precision", func(t *testing.T) {
		d := liveSnap(
			shared.RexRecord{State: "done", UpdatedAt: "2026-11-28T08:00:00.5+07:00"},
			shared.RexRecord{ID: "c", State: "error", UpdatedAt: "2026-11-28T01:00:00.500000Z"},
		)
		if d.State != StateError {
			t.Fatalf("cross-offset tie: got %s, want error", d.State)
		}

		dPrec := liveSnap(
			shared.RexRecord{State: "working", UpdatedAt: "2026-11-29T00:34:13.515431+07:00"},
			shared.RexRecord{ID: "c", State: "blocked", UpdatedAt: "2026-11-29T00:34:13.51543+07:00"},
		)
		if dPrec.State != StateWorking || dPrec.StateAt == nil || *dPrec.StateAt != 1_795_887_253_515_431 {
			t.Fatalf("sub-second precision: got %+v", dPrec)
		}
	})

	t.Run("app and msg taken only from picked record, invalid timestamp skipped", func(t *testing.T) {
		d := liveSnap(
			shared.RexRecord{State: "working", UpdatedAt: t1, App: strPtr("root-app"), Msg: strPtr("root-msg")},
			shared.RexRecord{ID: "c", State: "blocked", UpdatedAt: t2, App: strPtr("a"), Msg: strPtr("m")},
		)
		if d.App == nil || *d.App != "a" || d.Msg == nil || *d.Msg != "m" {
			t.Fatalf("app/msg = (%v, %v), want (a, m)", d.App, d.Msg)
		}

		dBad := liveSnap(shared.RexRecord{State: "done", UpdatedAt: "not a time"})
		if dBad.State != StateIdle || dBad.StateAt != nil || dBad.Root != nil {
			t.Fatalf("bad timestamp record: got %+v", dBad)
		}
	})
}
