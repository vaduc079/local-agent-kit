package cli

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	agentdomain "github.com/vaduc079/local-agent-kit/internal/agent/domain"
	mrdomain "github.com/vaduc079/local-agent-kit/internal/mr/domain"
	"github.com/vaduc079/local-agent-kit/internal/shared"
)

const (
	ansiReset    = "\x1b[0m"
	ansiBold     = "\x1b[1m"
	ansiCyan     = "\x1b[36m"
	ansiBoldCyan = "\x1b[1;36m"
)

func shouldUseColor(w io.Writer, env func(string) string) bool {
	if env("NO_COLOR") != "" || env("TERM") == "dumb" {
		return false
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

func formatHelp(text string, color bool) string {
	if !color {
		return text
	}

	lines := strings.Split(text, "\n")
	section := ""
	for i, line := range lines {
		if i == 0 && line != "" {
			lines[i] = ansiBold + line + ansiReset
			continue
		}
		switch line {
		case "Usage:", "Commands:", "Extensions:", "Flags:", "Arguments:":
			section = line
			lines[i] = ansiBoldCyan + line + ansiReset
			continue
		}
		if line == "" {
			section = ""
			continue
		}
		if strings.HasPrefix(line, "  ") && (section == "Commands:" || section == "Extensions:" || section == "Flags:" || section == "Arguments:") {
			rest := line[2:]
			if sep := strings.Index(rest, "  "); sep > 0 {
				lines[i] = "  " + ansiCyan + rest[:sep] + ansiReset + rest[sep:]
			} else {
				lines[i] = "  " + ansiCyan + rest + ansiReset
			}
		}
	}
	return strings.Join(lines, "\n")
}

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
