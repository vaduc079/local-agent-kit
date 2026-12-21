package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/vaduc079/local-agent-kit/internal/mr"
	mrdomain "github.com/vaduc079/local-agent-kit/internal/mr/domain"
	"github.com/vaduc079/local-agent-kit/internal/shared"
)

func (a *App) runMR(ctx context.Context, args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		_, _ = io.WriteString(a.stdout, mrHelp)
		return 0
	}

	sub := args[0]
	rest := args[1:]
	switch sub {
	case "inspect":
		return a.runMRInspect(ctx, rest)
	case "watch":
		return a.runMRWatch(ctx, rest)
	default:
		if strings.HasPrefix(sub, "-") {
			return writeInvalidArg(a.stderr, fmt.Sprintf("unknown flag: %s", sub))
		}
		return writeInvalidArg(a.stderr, fmt.Sprintf("unknown mr command: %s", sub))
	}
}

func (a *App) runMRInspect(ctx context.Context, args []string) int {
	if hasHelpFlag(args, nil) {
		_, _ = io.WriteString(a.stdout, mrInspectHelp)
		return 0
	}

	parsed, err := parseArgs(args, nil)
	if err != nil {
		return writeInvalidArg(a.stderr, err.Error())
	}
	if len(parsed.positionals) == 0 {
		return writeInvalidArg(a.stderr, "missing required argument <url>")
	}
	if len(parsed.positionals) > 1 {
		return writeInvalidArg(a.stderr, fmt.Sprintf("unexpected extra argument: %s", parsed.positionals[1]))
	}

	ref, err := mrdomain.ParseMrRef(parsed.positionals[0])
	if err != nil {
		return writeMRError(a.stderr, err)
	}

	out, err := a.mrs.Inspect(ctx, ref)
	if err != nil {
		return writeMRError(a.stderr, err)
	}
	writeJSON(a.stdout, out)
	return 0
}

func (a *App) runMRWatch(ctx context.Context, args []string) int {
	specs := map[string]flagSpec{
		"since":    {},
		"timeout":  {},
		"interval": {},
	}
	if hasHelpFlag(args, specs) {
		_, _ = io.WriteString(a.stdout, mrWatchHelp)
		return 0
	}

	parsed, err := parseArgs(args, specs)
	if err != nil {
		return writeInvalidArg(a.stderr, err.Error())
	}
	if len(parsed.positionals) == 0 {
		return writeInvalidArg(a.stderr, "missing required argument <url>")
	}
	if len(parsed.positionals) > 1 {
		return writeInvalidArg(a.stderr, fmt.Sprintf("unexpected extra argument: %s", parsed.positionals[1]))
	}

	ref, err := mrdomain.ParseMrRef(parsed.positionals[0])
	if err != nil {
		return writeMRError(a.stderr, err)
	}

	in := mr.WatchInput{
		Ref:      ref,
		Timeout:  mr.DefaultTimeout,
		Interval: mr.DefaultInterval,
	}
	if rawSince, ok := parsed.values["since"]; ok {
		b, decErr := mrdomain.DecodeCursor(rawSince)
		if decErr != nil {
			return writeMRError(a.stderr, decErr)
		}
		in.Since = &b
	}
	if rawTimeout, ok := parsed.values["timeout"]; ok {
		d, parseErr := shared.ParseDurationArg(rawTimeout)
		if parseErr != nil {
			return writeInvalidArg(a.stderr, parseErr.Error())
		}
		in.Timeout = d
	}
	if rawInterval, ok := parsed.values["interval"]; ok {
		d, parseErr := shared.ParseDurationArg(rawInterval)
		if parseErr != nil {
			return writeInvalidArg(a.stderr, parseErr.Error())
		}
		if d < mr.MinInterval {
			return writeInvalidArg(a.stderr, "Expected an interval of at least 10s")
		}
		in.Interval = d
	}

	out, err := a.mrs.Watch(ctx, in)
	if err != nil {
		return writeMRError(a.stderr, err)
	}
	writeJSON(a.stdout, out)
	if out.Status == mrdomain.WatchTimedOut {
		return 3
	}
	return 0
}

const mrHelp = `Inspect and watch GitLab merge requests.

Usage:
  lak mr <command> [arguments]

Commands:
  inspect        Show a merge request's state, pipeline, threads and merge verdict now.
  watch          Wait until a merge request changes, then print the changes. Exits 0 woke, 3 timed out.
`

const mrInspectHelp = `Show a merge request's state, pipeline, threads and merge verdict now.

Usage:
  lak mr inspect <url>
`

const mrWatchHelp = `Wait until a merge request changes, then print the changes. Exits 0 woke, 3 timed out.

Usage:
  lak mr watch <url> [--since <cursor>] [--timeout <duration>] [--interval <duration>]

Flags:
  --since        Report only changes after this cursor; without it, after the first read.
  --timeout      Such as 30m or 2h; defaults to 2h.
  --interval     How often to check, at least 10s; defaults to 60s.
`
