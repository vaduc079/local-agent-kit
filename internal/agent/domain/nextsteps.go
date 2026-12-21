package domain

import (
	"fmt"

	"github.com/vaduc079/local-agent-kit/internal/shared"
)

type StepKind string

const (
	StepSay StepKind = "Say"
	StepRun StepKind = "Run"
)

type StepVerb string

const (
	VerbWait    StepVerb = "wait"
	VerbSend    StepVerb = "send"
	VerbSubmit  StepVerb = "submit"
	VerbClose   StepVerb = "close"
	VerbInspect StepVerb = "inspect"
)

type NextStep struct {
	Kind  StepKind
	Verb  StepVerb
	ID    string
	Since *string // CanonicalTimestamp; nil omits --since
	Text  string
}

func Say(text string) NextStep {
	return NextStep{Kind: StepSay, Text: text}
}

func Run(verb StepVerb, id, text string, since *string) NextStep {
	var sinceCopy *string
	if since != nil {
		v := *since
		sinceCopy = &v
	}
	return NextStep{
		Kind:  StepRun,
		Verb:  verb,
		ID:    id,
		Since: sinceCopy,
		Text:  text,
	}
}

const (
	hintWaitNext       = "To wait until it finishes its turn or needs input, you can run this in the background:"
	hintTurnEnded      = "You can check its output."
	hintSendFollowUp   = "To send a follow-up, you can run:"
	hintCloseIt        = "To close it, you can run:"
	hintWaitMovesOn    = "To wait until it moves on, you can run:"
	hintClosePane      = "To close the pane, you can run:"
	hintTimedOut       = "It has not finished yet. To keep waiting, you can run:"
	hintNotLive        = "Its CLI has quit. To close the pane, you can run:"
	hintSendUncertain  = "The message may or may not have reached it. You may want to look at its terminal before retrying."
	hintCheckState     = "To check its state, you can run:"
	hintRexUnreachable = "The Rex server is not reachable; lak never starts it."
)

func hintBlocked(kind *BlockedKind) string {
	if kind == nil {
		return "It is blocked at a prompt, so submitting a message is refused. Read the prompt in its terminal and type the answer:"
	}
	return fmt.Sprintf("It is blocked at a prompt (%s), so submitting a message is refused. Read the prompt in its terminal and type the answer:", *kind)
}

func hintExited(exitCode *int) string {
	if exitCode == nil {
		return "Its CLI quit. You can read its output in its terminal."
	}
	return fmt.Sprintf("Its CLI quit with exit code %d. You can read its output in its terminal.", *exitCode)
}

func hintMaybeStarted(session, label string) string {
	return fmt.Sprintf("The agent may have started in session %s as %s. You may want to look there before retrying.", session, label)
}

func NewSteps(id, since string) []NextStep {
	return []NextStep{Run(VerbWait, id, hintWaitNext, &since)}
}

func SendSteps(id, since string) []NextStep {
	return []NextStep{Run(VerbWait, id, hintWaitNext, &since)}
}

func CloseSteps() []NextStep {
	return []NextStep{}
}

func InspectSteps(id string, derived Derived, readAt string) []NextStep {
	if derived.State == StateIdle || derived.State == StateWorking {
		return []NextStep{Run(VerbWait, id, hintWaitNext, &readAt)}
	}
	return stateSteps(id, string(derived.State), derived.Kind, formatOptMicros(derived.StateAt), derived.ExitCode)
}

func WaitWokeSteps(id string, d WakeDecision) []NextStep {
	return stateSteps(id, string(d.Reason), d.Kind, formatOptMicros(d.StateAt), d.ExitCode)
}

func WaitTimedOutSteps(id string, since *string) []NextStep {
	return []NextStep{Run(VerbWait, id, hintTimedOut, since)}
}

func BlockedSteps(id string, kind *BlockedKind, stateAt *string) []NextStep {
	return []NextStep{
		Run(VerbSend, id, hintBlocked(kind), nil),
		Run(VerbWait, id, hintWaitMovesOn, stateAt),
	}
}

func NotLiveSteps(id string) []NextStep {
	return []NextStep{Run(VerbClose, id, hintNotLive, nil)}
}

func SendUncertainSteps(id string) []NextStep {
	return []NextStep{
		Say(hintSendUncertain),
		Run(VerbInspect, id, hintCheckState, nil),
	}
}

func RuntimeUnavailableSteps() []NextStep {
	return []NextStep{Say(hintRexUnreachable)}
}

func MaybeStartedSteps(session, label string) []NextStep {
	return []NextStep{Say(hintMaybeStarted(session, label))}
}

func finishedSteps(id string) []NextStep {
	return []NextStep{
		Say(hintTurnEnded),
		Run(VerbSubmit, id, hintSendFollowUp, nil),
		Run(VerbClose, id, hintCloseIt, nil),
	}
}

func exitedSteps(id string, exitCode *int) []NextStep {
	return []NextStep{
		Say(hintExited(exitCode)),
		Run(VerbClose, id, hintClosePane, nil),
	}
}

func stateSteps(id, state string, kind *BlockedKind, stateAt *string, exitCode *int) []NextStep {
	switch state {
	case "done", "error", "aborted":
		return finishedSteps(id)
	case "blocked":
		return BlockedSteps(id, kind, stateAt)
	case "exited":
		return exitedSteps(id, exitCode)
	default:
		return []NextStep{}
	}
}

func formatOptMicros(us *int64) *string {
	if us == nil {
		return nil
	}
	s := shared.FormatTimestamp(*us)
	return &s
}
