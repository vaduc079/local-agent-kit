package domain

import (
	"slices"
	"testing"

	"github.com/vaduc079/local-agent-kit/internal/shared"
)

func renderForTest(steps []NextStep) []string {
	out := make([]string, 0, len(steps)*2)
	for _, s := range steps {
		if s.Kind == StepSay {
			out = append(out, s.Text)
			continue
		}
		cmd := "<run " + string(s.Verb) + " " + s.ID
		if s.Verb == VerbWait {
			if s.Since == nil {
				cmd += " since=null"
			} else {
				cmd += " since=" + *s.Since
			}
		}
		cmd += ">"
		out = append(out, s.Text, cmd)
	}
	return out
}

func TestNextStepsExactWording(t *testing.T) {
	const id = "block:1"
	const t1 = "2026-11-28T01:15:02.120000Z"
	const t2 = "2026-11-28T01:20:00.000000Z"
	u2, _ := shared.ParseTimestamp(t2)
	kPerm := BlockedPermission
	kQuest := BlockedQuestion

	cases := []struct {
		name  string
		steps []NextStep
		want  []string
	}{
		{
			name:  "new",
			steps: NewSteps(id, t1),
			want: []string{
				"To wait until it finishes its turn or needs input, you can run this in the background:",
				"<run wait block:1 since=" + t1 + ">",
			},
		},
		{
			name:  "send",
			steps: SendSteps(id, t1),
			want: []string{
				"To wait until it finishes its turn or needs input, you can run this in the background:",
				"<run wait block:1 since=" + t1 + ">",
			},
		},
		{
			name:  "close",
			steps: CloseSteps(),
			want:  []string{},
		},
		{
			name:  "wait woke done",
			steps: WaitWokeSteps(id, WakeDecision{Wake: true, Reason: ReasonDone, State: StateDone, StateAt: &u2}),
			want: []string{
				"You can check its output.",
				"To send a follow-up, you can run:",
				"<run submit block:1>",
				"To close it, you can run:",
				"<run close block:1>",
			},
		},
		{
			name:  "wait woke aborted",
			steps: WaitWokeSteps(id, WakeDecision{Wake: true, Reason: ReasonAborted, State: StateIdle, StateAt: &u2}),
			want: []string{
				"You can check its output.",
				"To send a follow-up, you can run:",
				"<run submit block:1>",
				"To close it, you can run:",
				"<run close block:1>",
			},
		},
		{
			name:  "wait woke blocked with kind",
			steps: WaitWokeSteps(id, WakeDecision{Wake: true, Reason: ReasonBlocked, State: StateBlocked, Kind: &kPerm, StateAt: &u2}),
			want: []string{
				"It is blocked at a prompt (permission), so submitting a message is refused. Read the prompt in its terminal and type the answer:",
				"<run send block:1>",
				"To wait until it moves on, you can run:",
				"<run wait block:1 since=" + t2 + ">",
			},
		},
		{
			name:  "wait woke blocked without kind or state_at",
			steps: WaitWokeSteps(id, WakeDecision{Wake: true, Reason: ReasonBlocked, State: StateBlocked}),
			want: []string{
				"It is blocked at a prompt, so submitting a message is refused. Read the prompt in its terminal and type the answer:",
				"<run send block:1>",
				"To wait until it moves on, you can run:",
				"<run wait block:1 since=null>",
			},
		},
		{
			name:  "wait woke blocked question grammar",
			steps: WaitWokeSteps(id, WakeDecision{Wake: true, Reason: ReasonBlocked, State: StateBlocked, Kind: &kQuest}),
			want: []string{
				"It is blocked at a prompt (question), so submitting a message is refused. Read the prompt in its terminal and type the answer:",
				"<run send block:1>",
				"To wait until it moves on, you can run:",
				"<run wait block:1 since=null>",
			},
		},
		{
			name:  "wait woke exited with code",
			steps: WaitWokeSteps(id, WakeDecision{Wake: true, Reason: ReasonExited, State: StateExited, ExitCode: intPtr(3)}),
			want: []string{
				"Its CLI quit with exit code 3. You can read its output in its terminal.",
				"To close the pane, you can run:",
				"<run close block:1>",
			},
		},
		{
			name:  "wait woke exited without code",
			steps: WaitWokeSteps(id, WakeDecision{Wake: true, Reason: ReasonExited, State: StateExited}),
			want: []string{
				"Its CLI quit. You can read its output in its terminal.",
				"To close the pane, you can run:",
				"<run close block:1>",
			},
		},
		{
			name:  "wait woke closed",
			steps: WaitWokeSteps(id, WakeDecision{Wake: true, Reason: ReasonClosed, State: StateClosed}),
			want:  []string{},
		},
		{
			name:  "wait timed out with since",
			steps: WaitTimedOutSteps(id, strPtr(t1)),
			want: []string{
				"It has not finished yet. To keep waiting, you can run:",
				"<run wait block:1 since=" + t1 + ">",
			},
		},
		{
			name:  "wait timed out without since",
			steps: WaitTimedOutSteps(id, nil),
			want: []string{
				"It has not finished yet. To keep waiting, you can run:",
				"<run wait block:1 since=null>",
			},
		},
		{
			name:  "inspect working uses readAt",
			steps: InspectSteps(id, Derived{State: StateWorking, StateAt: &u2}, t1),
			want: []string{
				"To wait until it finishes its turn or needs input, you can run this in the background:",
				"<run wait block:1 since=" + t1 + ">",
			},
		},
		{
			name:  "inspect done",
			steps: InspectSteps(id, Derived{State: StateDone, StateAt: &u2}, t1),
			want: []string{
				"You can check its output.",
				"To send a follow-up, you can run:",
				"<run submit block:1>",
				"To close it, you can run:",
				"<run close block:1>",
			},
		},
		{
			name:  "NOT_LIVE",
			steps: NotLiveSteps(id),
			want: []string{
				"Its CLI has quit. To close the pane, you can run:",
				"<run close block:1>",
			},
		},
		{
			name:  "SEND_UNCERTAIN",
			steps: SendUncertainSteps(id),
			want: []string{
				"The message may or may not have reached it. You may want to look at its terminal before retrying.",
				"To check its state, you can run:",
				"<run inspect block:1>",
			},
		},
		{
			name:  "RUNTIME_UNAVAILABLE",
			steps: RuntimeUnavailableSteps(),
			want: []string{
				"The Rex server is not reachable; lak never starts it.",
			},
		},
		{
			name:  "maybe started",
			steps: MaybeStartedSteps("session:1", "pi"),
			want: []string{
				"The agent may have started in session session:1 as pi. You may want to look there before retrying.",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := renderForTest(tc.steps)
			if !slices.Equal(got, tc.want) {
				t.Errorf("\ngot:  %#v\nwant: %#v", got, tc.want)
			}
		})
	}
}
