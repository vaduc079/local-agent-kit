package cli

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/vaduc079/local-agent-kit/internal/agent"
	agentdomain "github.com/vaduc079/local-agent-kit/internal/agent/domain"
	"github.com/vaduc079/local-agent-kit/internal/shared"
)

func (a *App) runAgent(ctx context.Context, args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		a.writeAgentHelp()
		return 0
	}

	sub := args[0]
	rest := args[1:]
	switch sub {
	case "new":
		return a.runAgentNew(ctx, rest)
	case "send":
		return a.runAgentSend(ctx, rest)
	case "wait":
		return a.runAgentWait(ctx, rest)
	case "inspect":
		return a.runAgentInspect(ctx, rest)
	case "close":
		return a.runAgentClose(ctx, rest)
	default:
		if strings.HasPrefix(sub, "-") {
			return writeInvalidArg(a.stderr, fmt.Sprintf("unknown flag: %s", sub))
		}
		return writeInvalidArg(a.stderr, fmt.Sprintf("unknown agent command: %s", sub))
	}
}

func (a *App) runAgentNew(ctx context.Context, args []string) int {
	specs := map[string]flagSpec{
		"harness": {},
		"model":   {},
		"effort":  {},
		"label":   {},
		"cwd":     {},
	}
	if hasHelpFlag(args, specs) {
		_, _ = io.WriteString(a.stdout, agentNewHelp)
		return 0
	}

	parsed, err := parseArgs(args, specs)
	if err != nil {
		return writeInvalidArg(a.stderr, err.Error())
	}

	var errs []string
	harness, hasHarness := parsed.values["harness"]
	if !hasHarness {
		errs = append(errs, "missing required flag --harness")
	}
	model, hasModel := parsed.values["model"]
	if !hasModel {
		errs = append(errs, "missing required flag --model")
	}
	if len(parsed.positionals) == 0 {
		errs = append(errs, "missing required argument <prompt>")
	} else if len(parsed.positionals) > 1 {
		errs = append(errs, fmt.Sprintf("unexpected extra argument: %s", parsed.positionals[1]))
	}
	if len(errs) > 0 {
		return writeInvalidArg(a.stderr, strings.Join(errs, "; "))
	}

	callerID, err := agent.DetectRuntime(a.env)
	if err != nil {
		return writeAgentError(a.stderr, err)
	}

	in := agentdomain.NewInput{
		Harness: agentdomain.Harness(harness),
		Model:   model,
		Prompt:  parsed.positionals[0],
	}
	if v, ok := parsed.values["effort"]; ok {
		in.Effort = &v
	}
	if v, ok := parsed.values["label"]; ok {
		in.Label = &v
	}
	if v, ok := parsed.values["cwd"]; ok {
		// CLI resolves relative --cwd via filepath.Abs; keep empty string untouched so
		// domain validation rejects `--cwd ""` as INVALID_ARGUMENT.
		if v != "" {
			abs, absErr := filepath.Abs(v)
			if absErr != nil {
				return writeInvalidArg(a.stderr, fmt.Sprintf("invalid cwd: %v", absErr))
			}
			v = abs
		}
		in.Cwd = &v
	}

	res, err := a.agents.New(ctx, callerID, in)
	if err != nil {
		return writeAgentError(a.stderr, err)
	}
	writeJSON(a.stdout, res.ToOutput(RenderAgentHints))
	return 0
}

func (a *App) runAgentSend(ctx context.Context, args []string) int {
	specs := map[string]flagSpec{
		"submit": {isBool: true},
	}
	if hasHelpFlag(args, specs) {
		_, _ = io.WriteString(a.stdout, agentSendHelp)
		return 0
	}

	parsed, err := parseArgs(args, specs)
	if err != nil {
		return writeInvalidArg(a.stderr, err.Error())
	}

	if len(parsed.positionals) == 0 {
		return writeInvalidArg(a.stderr, "missing required argument <id>")
	}
	if len(parsed.positionals) > 2 {
		return writeInvalidArg(a.stderr, fmt.Sprintf("unexpected extra argument: %s", parsed.positionals[2]))
	}

	// Check runtime AFTER syntax/arity parsing and BEFORE reading stdin or domain validation.
	if _, err := agent.DetectRuntime(a.env); err != nil {
		return writeAgentError(a.stderr, err)
	}

	id := parsed.positionals[0]
	var text string
	if len(parsed.positionals) == 2 {
		text = parsed.positionals[1]
	} else {
		raw, readErr := readAllContext(ctx, a.stdin)
		if readErr != nil {
			if ctx.Err() != nil {
				return writeAgentError(a.stderr, ctx.Err())
			}
			return writeInvalidArg(a.stderr, fmt.Sprintf("Could not read stdin: %v", readErr))
		}
		text = stripOneTrailingNewline(string(raw))
	}

	res, err := a.agents.Send(ctx, agentdomain.SendInput{
		ID:     id,
		Text:   text,
		Submit: parsed.bools["submit"],
	})
	if err != nil {
		return writeAgentError(a.stderr, err)
	}
	writeJSON(a.stdout, res.ToOutput(RenderAgentHints))
	return 0
}

func readAllContext(ctx context.Context, r io.Reader) ([]byte, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	type result struct {
		data []byte
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		data, err := io.ReadAll(r)
		ch <- result{data: data, err: err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		return res.data, res.err
	}
}

func (a *App) runAgentWait(ctx context.Context, args []string) int {
	specs := map[string]flagSpec{
		"since":   {},
		"timeout": {},
	}
	if hasHelpFlag(args, specs) {
		_, _ = io.WriteString(a.stdout, agentWaitHelp)
		return 0
	}

	parsed, err := parseArgs(args, specs)
	if err != nil {
		return writeInvalidArg(a.stderr, err.Error())
	}

	if len(parsed.positionals) == 0 {
		return writeInvalidArg(a.stderr, "missing required argument <id>")
	}
	if len(parsed.positionals) > 1 {
		return writeInvalidArg(a.stderr, fmt.Sprintf("unexpected extra argument: %s", parsed.positionals[1]))
	}

	if _, err := agent.DetectRuntime(a.env); err != nil {
		return writeAgentError(a.stderr, err)
	}

	in := agentdomain.WaitInput{
		ID:      parsed.positionals[0],
		Timeout: agentdomain.DefaultWaitTimeoutMs,
	}
	if rawSince, ok := parsed.values["since"]; ok {
		us, parseErr := shared.ParseTimestamp(rawSince)
		if parseErr != nil {
			return writeInvalidArg(a.stderr, fmt.Sprintf("invalid --since timestamp: %v", parseErr))
		}
		in.Since = &us
	}
	if rawTimeout, ok := parsed.values["timeout"]; ok {
		d, parseErr := shared.ParseDurationArg(rawTimeout)
		if parseErr != nil {
			return writeInvalidArg(a.stderr, parseErr.Error())
		}
		in.Timeout = d.Milliseconds()
	}

	res, err := a.agents.Wait(ctx, in)
	if err != nil {
		return writeAgentError(a.stderr, err)
	}
	out := res.ToOutput(RenderAgentHints)
	writeJSON(a.stdout, out)
	if out.Status == agentdomain.WaitTimedOut {
		return 3
	}
	return 0
}

func (a *App) runAgentInspect(ctx context.Context, args []string) int {
	if hasHelpFlag(args, nil) {
		_, _ = io.WriteString(a.stdout, agentInspectHelp)
		return 0
	}

	parsed, err := parseArgs(args, nil)
	if err != nil {
		return writeInvalidArg(a.stderr, err.Error())
	}
	if len(parsed.positionals) == 0 {
		return writeInvalidArg(a.stderr, "missing required argument <id>")
	}
	if len(parsed.positionals) > 1 {
		return writeInvalidArg(a.stderr, fmt.Sprintf("unexpected extra argument: %s", parsed.positionals[1]))
	}

	if _, err := agent.DetectRuntime(a.env); err != nil {
		return writeAgentError(a.stderr, err)
	}

	res, err := a.agents.Inspect(ctx, agentdomain.InspectInput{ID: parsed.positionals[0]})
	if err != nil {
		return writeAgentError(a.stderr, err)
	}
	writeJSON(a.stdout, res.ToOutput(RenderAgentHints))
	return 0
}

func (a *App) runAgentClose(ctx context.Context, args []string) int {
	if hasHelpFlag(args, nil) {
		_, _ = io.WriteString(a.stdout, agentCloseHelp)
		return 0
	}

	parsed, err := parseArgs(args, nil)
	if err != nil {
		return writeInvalidArg(a.stderr, err.Error())
	}
	if len(parsed.positionals) == 0 {
		return writeInvalidArg(a.stderr, "missing required argument <id>")
	}
	if len(parsed.positionals) > 1 {
		return writeInvalidArg(a.stderr, fmt.Sprintf("unexpected extra argument: %s", parsed.positionals[1]))
	}

	if _, err := agent.DetectRuntime(a.env); err != nil {
		return writeAgentError(a.stderr, err)
	}

	res, err := a.agents.Close(ctx, agentdomain.CloseInput{ID: parsed.positionals[0]})
	if err != nil {
		return writeAgentError(a.stderr, err)
	}
	writeJSON(a.stdout, res.ToOutput(RenderAgentHints))
	return 0
}

func stripOneTrailingNewline(s string) string {
	if strings.HasSuffix(s, "\r\n") {
		return s[:len(s)-2]
	}
	if strings.HasSuffix(s, "\n") {
		return s[:len(s)-1]
	}
	return s
}

func (a *App) writeAgentHelp() {
	_, _ = io.WriteString(a.stdout, agentHelp)
}

const agentHelp = `Start, message, wait on, inspect and close CLI agents.

Usage:
  lak agent <command> [arguments]

Commands:
  new            Start a CLI agent with a first prompt in a new terminal window.
  send           Type text into an agent's terminal, such as an answer to its prompt. With --submit, send it as a message.
  wait           Wait until an agent shows a new lifecycle state. Exits 0 woke, 3 timed out.
  inspect        Show an agent's current lifecycle state.
  close          Close an agent's terminal, which ends its CLI.
`

const agentNewHelp = `Start a CLI agent with a first prompt in a new terminal window.

Usage:
  lak agent new --harness <name> --model <model> [--effort <level>] [--label <title>] [--cwd <dir>] -- <prompt>

Flags:
  --harness      claude, codex, pi or agy. (required)
  --model        Model name. (required)
  --effort       Reasoning effort level (model-dependent); defaults to the harness's default.
  --label        Window title; defaults to the harness.
  --cwd          Defaults to the current directory.
`

const agentSendHelp = `Type text into an agent's terminal, such as an answer to its prompt. With --submit, send it as a message.

Usage:
  lak agent send [--submit] <id> [-- <text>]

Flags:
  --submit       Paste the text and press Enter as one input, to send a message. Refused while the agent is blocked at a prompt or has quit.
`

const agentWaitHelp = `Wait until an agent shows a new lifecycle state. Exits 0 woke, 3 timed out.

Usage:
  lak agent wait <id> [--since <timestamp>] [--timeout <duration>]

Flags:
  --since        Wake only on a state newer than this.
  --timeout      Such as 90s, 30m or 2h; defaults to 2h.
`

const agentInspectHelp = `Show an agent's current lifecycle state.

Usage:
  lak agent inspect <id>
`

const agentCloseHelp = `Close an agent's terminal, which ends its CLI.

Usage:
  lak agent close <id>
`
