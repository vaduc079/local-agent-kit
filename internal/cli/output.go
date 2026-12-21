package cli

import (
	"encoding/json"
	"errors"
	"io"

	agentdomain "github.com/vaduc079/local-agent-kit/internal/agent/domain"
	mrdomain "github.com/vaduc079/local-agent-kit/internal/mr/domain"
	"github.com/vaduc079/local-agent-kit/internal/shared"
)

func writeJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeInvalidArg(stderr io.Writer, msg string) int {
	writeJSON(stderr, shared.NewErrorPayload("INVALID_ARGUMENT", msg, nil))
	return shared.ExitCode("INVALID_ARGUMENT")
}

func writeAgentError(stderr io.Writer, err error) int {
	var ae *agentdomain.AgentError
	if errors.As(err, &ae) {
		payload := shared.NewErrorPayload(string(ae.Code), ae.Message, RenderAgentHints(ae.Steps))
		writeJSON(stderr, payload)
		return shared.ExitCode(string(ae.Code))
	}
	payload := shared.NewErrorPayload(string(agentdomain.ErrRuntimeError), err.Error(), nil)
	writeJSON(stderr, payload)
	return shared.ExitCode(string(agentdomain.ErrRuntimeError))
}

func writeMRError(stderr io.Writer, err error) int {
	var me *mrdomain.MrError
	if errors.As(err, &me) {
		payload := shared.NewErrorPayload(string(me.Code), me.Message, nil)
		writeJSON(stderr, payload)
		return shared.ExitCode(string(me.Code))
	}
	payload := shared.NewErrorPayload(string(mrdomain.ErrForgeError), err.Error(), nil)
	writeJSON(stderr, payload)
	return shared.ExitCode(string(mrdomain.ErrForgeError))
}

// RenderAgentHints renders agent domain NextSteps for CLI responses.
func RenderAgentHints(steps []agentdomain.NextStep) []string {
	hints := make([]string, 0, len(steps)*2)
	for _, s := range steps {
		switch s.Kind {
		case agentdomain.StepSay:
			hints = append(hints, s.Text)
		case agentdomain.StepRun:
			hints = append(hints, s.Text, renderCLICommand(s))
		}
	}
	return hints
}

func renderCLICommand(s agentdomain.NextStep) string {
	switch s.Verb {
	case agentdomain.VerbWait:
		if s.Since == nil {
			return "lak agent wait " + s.ID
		}
		return "lak agent wait " + s.ID + " --since " + *s.Since
	case agentdomain.VerbSend:
		return "lak agent send " + s.ID + " -- <text>"
	case agentdomain.VerbSubmit:
		return "lak agent send " + s.ID + " --submit -- <text>"
	case agentdomain.VerbClose:
		return "lak agent close " + s.ID
	case agentdomain.VerbInspect:
		return "lak agent inspect " + s.ID
	default:
		return ""
	}
}
