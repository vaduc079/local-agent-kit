package domain

import "github.com/vaduc079/local-agent-kit/internal/shared"

type RootView struct {
	State State
	At    int64
}

type Derived struct {
	State    State
	StateAt  *int64 // epoch µs | nil
	Kind     *BlockedKind
	ExitCode *int
	App      *string
	Msg      *string
	Root     *RootView
}

type candidate struct {
	id     string
	isRoot bool
	state  State
	at     int64
	record shared.RexRecord
}

func rexState(s string) State {
	switch State(s) {
	case StateIdle, StateWorking, StateDone, StateBlocked, StateError:
		return State(s)
	default:
		return StateIdle
	}
}

// Tie order at equal updated_at: child blocked (3) > child error (2) > root ANY state (1).
func candidateRank(c candidate) int {
	if c.isRoot {
		return 1
	}
	if c.state == StateBlocked {
		return 3
	}
	return 2
}

func candidateBeats(c, best candidate) bool {
	if c.at != best.at {
		return c.at > best.at
	}
	if rc, rb := candidateRank(c), candidateRank(best); rc != rb {
		return rc > rb
	}
	return c.id < best.id
}

func DeriveState(read shared.RexRead) Derived {
	if read.Gone {
		return Derived{State: StateClosed}
	}

	if read.Snapshot.Child == nil && read.Snapshot.LastExit != nil {
		var exitCode *int
		if read.Snapshot.LastExit.ExitCode != nil {
			code := *read.Snapshot.LastExit.ExitCode
			exitCode = &code
		}
		return Derived{State: StateExited, ExitCode: exitCode}
	}

	var best *candidate
	var root *candidate
	for _, r := range read.Snapshot.Records {
		isRoot := r.ID == ""
		state := rexState(r.State)
		if !isRoot && state != StateBlocked && state != StateError {
			continue
		}
		at, err := shared.ParseTimestamp(r.UpdatedAt)
		if err != nil {
			continue
		}
		c := candidate{
			id:     r.ID,
			isRoot: isRoot,
			state:  state,
			at:     at,
			record: r,
		}
		if best == nil || candidateBeats(c, *best) {
			cp := c
			best = &cp
		}
		if c.isRoot && (root == nil || c.at > root.at) {
			cp := c
			root = &cp
		}
	}

	var rootView *RootView
	if root != nil {
		rootView = &RootView{State: root.state, At: root.at}
	}
	if best == nil {
		return Derived{State: StateIdle, Root: rootView}
	}

	stateAt := best.at
	out := Derived{
		State:   best.state,
		StateAt: &stateAt,
		Root:    rootView,
	}
	if best.state == StateBlocked && best.record.Kind != nil {
		if k, ok := ParseBlockedKind(*best.record.Kind); ok {
			out.Kind = &k
		}
	}
	if best.record.App != nil {
		app := *best.record.App
		out.App = &app
	}
	if best.record.Msg != nil {
		msg := *best.record.Msg
		out.Msg = &msg
	}
	return out
}
