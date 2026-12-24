package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/vaduc079/local-agent-kit/internal/agent"
	"github.com/vaduc079/local-agent-kit/internal/ext"
	"github.com/vaduc079/local-agent-kit/internal/mr"
)

const DefaultVersion = "0.0.0"

// Config provides all dependencies for the CLI router.
type Config struct {
	Version     string
	Env         func(string) string
	Stdin       io.Reader
	Stdout      io.Writer
	Stderr      io.Writer
	Agents      *agent.Service
	MRs         *mr.Service
	ServeMCP    func(ctx context.Context) error
	ExtExec     func(cmd string, args []string) (handled bool, err error)
	ExtDiscover func() []ext.Extension
}

type App struct {
	version     string
	env         func(string) string
	stdin       io.Reader
	stdout      io.Writer
	stderr      io.Writer
	agents      *agent.Service
	mrs         *mr.Service
	serveMCP    func(ctx context.Context) error
	extExec     func(cmd string, args []string) (handled bool, err error)
	extDiscover func() []ext.Extension
}

func NewApp(cfg Config) *App {
	version := cfg.Version
	if version == "" {
		version = DefaultVersion
	}
	env := cfg.Env
	if env == nil {
		env = os.Getenv
	}
	stdin := cfg.Stdin
	if stdin == nil {
		stdin = os.Stdin
	}
	stdout := cfg.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	stderr := cfg.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}
	extExec := cfg.ExtExec
	if extExec == nil {
		extExec = defaultExtExec
	}
	extDiscover := cfg.ExtDiscover
	if extDiscover == nil {
		extDiscover = ext.Discover
	}
	return &App{
		version:     version,
		env:         env,
		stdin:       stdin,
		stdout:      stdout,
		stderr:      stderr,
		agents:      cfg.Agents,
		mrs:         cfg.MRs,
		serveMCP:    cfg.ServeMCP,
		extExec:     extExec,
		extDiscover: extDiscover,
	}
}

func defaultExtExec(cmd string, args []string) (bool, error) {
	path, ok := ext.Find(cmd)
	if !ok {
		return false, nil
	}
	return true, ext.Exec(path, args, os.Environ())
}

// Run dispatches CLI arguments and returns the process exit code (0, 1, 2, 3, or 4).
func (a *App) Run(ctx context.Context, args []string) int {
	if len(args) == 0 {
		a.writeRootHelp()
		return 0
	}

	first := args[0]
	switch first {
	case "-h", "--help":
		a.writeRootHelp()
		return 0
	case "--version":
		if len(args) > 1 {
			return writeInvalidArg(a.stderr, fmt.Sprintf("unexpected argument after --version: %s", args[1]))
		}
		_, _ = fmt.Fprintln(a.stdout, a.version)
		return 0
	case "agent":
		return a.runAgent(ctx, args[1:])
	case "mr", "merge-request", "pr", "pull-request":
		return a.runMR(ctx, args[1:])
	case "mcp":
		return a.runMCP(ctx, args[1:])
	}

	if strings.HasPrefix(first, "-") {
		return writeInvalidArg(a.stderr, fmt.Sprintf("unknown flag: %s", first))
	}

	handled, err := a.extExec(first, args[1:])
	if handled {
		if err != nil {
			return writeAgentError(a.stderr, err)
		}
		return 0
	}
	return writeInvalidArg(a.stderr, fmt.Sprintf("unknown command: %s", first))
}

func (a *App) writeRootHelp() {
	var b strings.Builder
	b.WriteString("lak — local-agent-kit\n\n")
	b.WriteString("Usage:\n")
	b.WriteString("  lak <command> [arguments]\n\n")
	b.WriteString("Commands:\n")
	b.WriteString("  agent          Start, message, wait on, inspect and close CLI agents.\n")
	b.WriteString("  mr             Inspect and watch GitLab MRs and GitHub PRs. (aliases: merge-request, pr, pull-request)\n")
	b.WriteString("  mcp            Serve tools over MCP on stdio.\n")

	if exts := a.extDiscover(); len(exts) > 0 {
		b.WriteString("\nExtensions:\n")
		for _, e := range exts {
			b.WriteString(e.FormatSummary())
			b.WriteByte('\n')
		}
	}

	b.WriteString("\nFlags:\n")
	b.WriteString("  -h, --help     Show help\n")
	b.WriteString("  --version      Show version\n")
	a.writeHelp(b.String())
}

func (a *App) writeHelp(text string) {
	_, _ = io.WriteString(a.stdout, formatHelp(text, shouldUseColor(a.stdout, a.env)))
}

// --- Zero-dep CLI flag parser ---

type flagSpec struct {
	isBool bool
}

type parsedArgs struct {
	values      map[string]string
	bools       map[string]bool
	positionals []string
}

func hasHelpFlag(args []string, specs map[string]flagSpec) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return false
		}
		if arg == "-h" || arg == "--help" {
			return true
		}
		if strings.HasPrefix(arg, "--") {
			name, _, hasEq := strings.Cut(arg[2:], "=")
			if !hasEq {
				if spec, ok := specs[name]; ok && !spec.isBool {
					i++
				}
			}
		}
	}
	return false
}

func parseArgs(args []string, specs map[string]flagSpec) (parsedArgs, error) {
	res := parsedArgs{
		values: make(map[string]string),
		bools:  make(map[string]bool),
	}

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			res.positionals = append(res.positionals, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			res.positionals = append(res.positionals, arg)
			continue
		}
		if !strings.HasPrefix(arg, "--") {
			return parsedArgs{}, fmt.Errorf("unknown flag: %s", arg)
		}

		body := arg[2:]
		name, eqVal, hasEq := strings.Cut(body, "=")
		spec, ok := specs[name]
		if !ok {
			return parsedArgs{}, fmt.Errorf("unknown flag: --%s", name)
		}

		if spec.isBool {
			if !hasEq {
				res.bools[name] = true
				continue
			}
			switch eqVal {
			case "true":
				res.bools[name] = true
			case "false":
				res.bools[name] = false
			default:
				return parsedArgs{}, fmt.Errorf("invalid boolean value for --%s: %q", name, eqVal)
			}
			continue
		}

		if hasEq {
			res.values[name] = eqVal
			continue
		}
		if i+1 >= len(args) {
			return parsedArgs{}, fmt.Errorf("flag --%s requires a value", name)
		}
		i++
		res.values[name] = args[i]
	}

	return res, nil
}
