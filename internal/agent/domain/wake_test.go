package domain

import (
	"testing"

	"github.com/vaduc079/local-agent-kit/internal/shared"
)

func int64Ptr(v int64) *int64 { return &v }

func TestDecideWake(t *testing.T) {
	const inputSince int64 = 1_000_000_000_000
	const requestedAt = inputSince + 5_000
	const workingAt = inputSince - 2_000
	rootIdle := &RootView{State: StateIdle, At: workingAt + 1}
	rootWorking := &RootView{State: StateWorking, At: workingAt + 1}

	t.Run("done/blocked/error wake on strict > since with cursor max(T_req, state_at)", func(t *testing.T) {
		for _, s := range []State{StateDone, StateBlocked, StateError} {
			d := DecideWake(Derived{State: s, StateAt: int64Ptr(inputSince + 10)}, int64Ptr(inputSince), requestedAt, nil)
			if !d.Wake || d.Reason != WaitReason(s) || d.Since != requestedAt {
				t.Fatalf("%s: got %+v", s, d)
			}
			dNewer := DecideWake(Derived{State: s, StateAt: int64Ptr(requestedAt + 7)}, int64Ptr(inputSince), requestedAt, nil)
			if !dNewer.Wake || dNewer.Since != requestedAt+7 {
				t.Fatalf("%s newer than T_req: got %+v", s, dNewer)
			}
		}

		if DecideWake(Derived{State: StateDone, StateAt: int64Ptr(inputSince - 1)}, int64Ptr(inputSince), requestedAt, nil).Wake {
			t.Error("state_at < since should be quiet")
		}
		if DecideWake(Derived{State: StateDone, StateAt: int64Ptr(inputSince)}, int64Ptr(inputSince), requestedAt, nil).Wake {
			t.Error("state_at == since should be quiet")
		}
		if !DecideWake(Derived{State: StateDone, StateAt: int64Ptr(inputSince + 1)}, int64Ptr(inputSince), requestedAt, nil).Wake {
			t.Error("state_at > since should wake")
		}
		// nil since wakes even with nil state_at
		d := DecideWake(Derived{State: StateDone, StateAt: nil}, nil, requestedAt, nil)
		if !d.Wake || d.Reason != ReasonDone || d.Since != requestedAt {
			t.Fatalf("nil since: got %+v", d)
		}
	})

	t.Run("exited and closed always wake regardless of since", func(t *testing.T) {
		for _, s := range []State{StateExited, StateClosed} {
			for _, since := range []*int64{nil, int64Ptr(inputSince), int64Ptr(requestedAt + 100)} {
				d := DecideWake(Derived{State: s, ExitCode: intPtr(3)}, since, requestedAt, nil)
				if !d.Wake || d.Reason != WaitReason(s) || d.Since != requestedAt {
					t.Fatalf("%s: got %+v", s, d)
				}
			}
		}
	})

	t.Run("aborted requires derived idle and root idle strictly after workingAt", func(t *testing.T) {
		// startup idle (workingAt == nil) is quiet
		if DecideWake(Derived{State: StateIdle, Root: rootIdle}, int64Ptr(inputSince), requestedAt, nil).Wake {
			t.Error("startup idle should be quiet")
		}
		// root idle at or before workingAt is quiet
		if DecideWake(Derived{State: StateIdle, Root: &RootView{State: StateIdle, At: workingAt}}, int64Ptr(inputSince), requestedAt, int64Ptr(workingAt)).Wake {
			t.Error("root idle == workingAt should be quiet")
		}
		// aborted wakes
		d := DecideWake(Derived{State: StateIdle, StateAt: int64Ptr(requestedAt + 3), Root: rootIdle}, int64Ptr(inputSince), requestedAt, int64Ptr(workingAt))
		if !d.Wake || d.Reason != ReasonAborted || d.Since != requestedAt+3 {
			t.Fatalf("aborted: got %+v", d)
		}
		// masked child blocked at/before since does NOT wake aborted!
		const childAt int64 = 1_800_000_000_000_000
		derived := DeriveState(shared.RexRead{
			Snapshot: shared.RexSnapshot{
				Records: []shared.RexRecord{
					{State: "idle", UpdatedAt: shared.FormatTimestamp(childAt - 1)},
					{ID: "c1", State: "blocked", UpdatedAt: shared.FormatTimestamp(childAt)},
				},
				Child: map[string]any{"pid": 1},
			},
		})
		if derived.State != StateBlocked {
			t.Fatalf("derived.State = %s, want blocked", derived.State)
		}
		if DecideWake(derived, int64Ptr(childAt), requestedAt, int64Ptr(workingAt)).Wake {
			t.Error("child blocked masking root idle should stay quiet, not abort")
		}
		// working never wakes
		if DecideWake(Derived{State: StateWorking, StateAt: int64Ptr(inputSince + 10), Root: rootWorking}, nil, requestedAt, int64Ptr(workingAt)).Wake {
			t.Error("working must never wake")
		}
	})
}

func TestWakeOnEvent(t *testing.T) {
	const eventAt int64 = 1_800_000_000_000_000
	const now = eventAt + 9_000
	const workedAt = eventAt - 1_000

	statusEv := func(id, state string, at int64, kind *string) shared.Observation {
		return shared.Observation{
			Type: shared.ObsStatus,
			ID:   id,
			Record: &shared.RexRecord{
				State:     state,
				Kind:      kind,
				UpdatedAt: shared.FormatTimestamp(at),
			},
		}
	}

	t.Run("root done/blocked/error and child blocked/error use event updated_at as cursor", func(t *testing.T) {
		for _, s := range []string{"done", "blocked", "error"} {
			d := WakeOnEvent(statusEv("", s, eventAt, nil), int64Ptr(eventAt-1), nil, now)
			if !d.Wake || d.Reason != WaitReason(s) || d.Since != eventAt || d.StateAt == nil || *d.StateAt != eventAt {
				t.Fatalf("root %s: got %+v", s, d)
			}
			if WakeOnEvent(statusEv("", s, eventAt, nil), int64Ptr(eventAt), nil, now).Wake {
				t.Errorf("root %s at == since should be quiet", s)
			}
		}

		dBlk := WakeOnEvent(statusEv("c1", "blocked", eventAt, strPtr("question")), nil, nil, now)
		if !dBlk.Wake || dBlk.Kind == nil || *dBlk.Kind != BlockedQuestion || dBlk.Since != eventAt {
			t.Fatalf("child blocked: got %+v", dBlk)
		}
		dBadKind := WakeOnEvent(statusEv("c1", "blocked", eventAt, strPtr("weird")), nil, nil, now)
		if !dBadKind.Wake || dBadKind.Kind != nil {
			t.Fatalf("child blocked bad kind: got %+v", dBadKind)
		}
	})

	t.Run("child non-blocked/non-error ignored and leaves workingAt unchanged", func(t *testing.T) {
		for _, s := range []string{"working", "done", "idle", "sleeping"} {
			d := WakeOnEvent(statusEv("c1", s, eventAt, nil), nil, int64Ptr(workedAt), now)
			if d.Wake || d.WorkingAt == nil || *d.WorkingAt != workedAt {
				t.Fatalf("child %s: got %+v", s, d)
			}
		}
	})

	t.Run("root working updates workingAt regardless of since and never decreases", func(t *testing.T) {
		d1 := WakeOnEvent(statusEv("", "working", eventAt-5, nil), int64Ptr(eventAt), nil, now)
		if d1.Wake || d1.WorkingAt == nil || *d1.WorkingAt != eventAt-5 {
			t.Fatalf("root working before since: got %+v", d1)
		}
		d2 := WakeOnEvent(statusEv("", "working", workedAt-1, nil), nil, int64Ptr(workedAt), now)
		if d2.Wake || d2.WorkingAt == nil || *d2.WorkingAt != workedAt {
			t.Fatalf("older root working must not decrease workingAt: got %+v", d2)
		}
		d3 := WakeOnEvent(statusEv("", "working", workedAt+1, nil), nil, int64Ptr(workedAt), now)
		if d3.Wake || d3.WorkingAt == nil || *d3.WorkingAt != workedAt+1 {
			t.Fatalf("newer root working must raise workingAt: got %+v", d3)
		}
	})

	t.Run("root idle and unknown state wake aborted after workingAt", func(t *testing.T) {
		if WakeOnEvent(statusEv("", "idle", eventAt, nil), nil, nil, now).Wake {
			t.Error("startup idle must be quiet")
		}
		if WakeOnEvent(statusEv("", "sleeping", eventAt, nil), nil, nil, now).Wake {
			t.Error("startup unknown state must be quiet")
		}
		d := WakeOnEvent(statusEv("", "idle", eventAt, nil), int64Ptr(eventAt-1), int64Ptr(workedAt), now)
		if !d.Wake || d.Reason != ReasonAborted || d.State != StateIdle || d.Since != eventAt {
			t.Fatalf("aborted: got %+v", d)
		}
		dUnk := WakeOnEvent(statusEv("", "sleeping", eventAt, nil), nil, int64Ptr(workedAt), now)
		if !dUnk.Wake || dUnk.Reason != ReasonAborted || dUnk.State != StateIdle {
			t.Fatalf("unknown root state aborted: got %+v", dUnk)
		}
		if WakeOnEvent(statusEv("", "idle", workedAt, nil), int64Ptr(workedAt-500), int64Ptr(workedAt), now).Wake {
			t.Error("held-back root idle <= workingAt must stay quiet")
		}
	})

	t.Run("exited and closed always wake with wall clock cursor", func(t *testing.T) {
		dExit := WakeOnEvent(shared.Observation{Type: shared.ObsExited, ExitCode: intPtr(2)}, int64Ptr(now+1), nil, now)
		if !dExit.Wake || dExit.Reason != ReasonExited || dExit.StateAt != nil || dExit.Since != now || dExit.ExitCode == nil || *dExit.ExitCode != 2 {
			t.Fatalf("exited: got %+v", dExit)
		}
		dClosed := WakeOnEvent(shared.Observation{Type: shared.ObsClosed}, int64Ptr(now+1), int64Ptr(workedAt), now)
		if !dClosed.Wake || dClosed.Reason != ReasonClosed || dClosed.Since != now || dClosed.WorkingAt == nil || *dClosed.WorkingAt != workedAt {
			t.Fatalf("closed: got %+v", dClosed)
		}
	})

	t.Run("unparseable updated_at is quiet and leaves workingAt unchanged", func(t *testing.T) {
		ev := shared.Observation{Type: shared.ObsStatus, ID: "", Record: &shared.RexRecord{State: "done", UpdatedAt: "garbage"}}
		d := WakeOnEvent(ev, nil, int64Ptr(workedAt), now)
		if d.Wake || d.WorkingAt == nil || *d.WorkingAt != workedAt {
			t.Fatalf("garbage updated_at: got %+v", d)
		}
	})
}
