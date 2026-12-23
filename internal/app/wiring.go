package app

import (
	"context"
	"io"
	"os"

	"github.com/vaduc079/local-agent-kit/internal/agent"
	"github.com/vaduc079/local-agent-kit/internal/cli"
	"github.com/vaduc079/local-agent-kit/internal/ext"
	"github.com/vaduc079/local-agent-kit/internal/integrations/antigravity"
	"github.com/vaduc079/local-agent-kit/internal/integrations/claude"
	"github.com/vaduc079/local-agent-kit/internal/integrations/codex"
	"github.com/vaduc079/local-agent-kit/internal/integrations/github"
	"github.com/vaduc079/local-agent-kit/internal/integrations/gitlab"
	"github.com/vaduc079/local-agent-kit/internal/integrations/pi"
	"github.com/vaduc079/local-agent-kit/internal/integrations/rex"
	"github.com/vaduc079/local-agent-kit/internal/mcp"
	"github.com/vaduc079/local-agent-kit/internal/mr"
	mrdomain "github.com/vaduc079/local-agent-kit/internal/mr/domain"
	"github.com/vaduc079/local-agent-kit/internal/shared"
)

// Version is set at build time via -ldflags "-X github.com/vaduc079/local-agent-kit/internal/app.Version=...".
var Version = "0.0.0"

// Dependencies holds injectable edges for app.Run. Zero fields default to production adapters.
type Dependencies struct {
	Clock       shared.Clock
	Env         func(string) string
	Getwd       func() (string, error)
	Stdin       io.Reader
	Stdout      io.Writer
	Stderr      io.Writer
	Runtime     agent.Runtime
	Forge       mr.Forge
	ExtExec     func(cmd string, args []string) (handled bool, err error)
	ExtDiscover func() []ext.Extension
}

// DefaultDependencies returns production dependencies backed by OS I/O, Rex, and GitLab/GitHub HTTP/2.
func DefaultDependencies() Dependencies {
	return Dependencies{
		Clock:  shared.SystemClock{},
		Env:    os.Getenv,
		Getwd:  os.Getwd,
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
	}
}

// Run is the sole integration wiring point connecting integrations, domain services, CLI, MCP, and extensions.
func Run(ctx context.Context, args []string, deps Dependencies) int {
	clock := deps.Clock
	if clock == nil {
		clock = shared.SystemClock{}
	}
	env := deps.Env
	if env == nil {
		env = os.Getenv
	}
	getwd := deps.Getwd
	if getwd == nil {
		getwd = os.Getwd
	}
	stdin := deps.Stdin
	if stdin == nil {
		stdin = os.Stdin
	}
	stdout := deps.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	stderr := deps.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}

	rt := deps.Runtime
	if rt == nil {
		rt = rex.NewRuntime(rex.NewClient(rex.ExecRunner{}))
	}
	fg := deps.Forge
	if fg == nil {
		fg = mr.NewForgeRouter(map[mrdomain.ForgeKind]mr.Forge{
			mrdomain.ForgeGitLab: gitlab.NewForge(gitlab.NewClient(gitlab.NewDefaultTokenProvider(env))),
			mrdomain.ForgeGitHub: github.NewForge(github.NewClient(github.NewDefaultTokenProvider(env))),
		})
	}

	harnesses := []agent.Harness{
		claude.NewHarness(),
		codex.NewHarness(),
		pi.NewHarness(),
		antigravity.NewHarness(),
	}
	agentSvc := agent.NewService(rt, harnesses, clock, getwd)
	mrSvc := mr.NewService(fg, clock)

	mcpSrv := mcp.NewServer(mcp.ServerConfig{
		Version: Version,
		Env:     env,
		Agents:  agentSvc,
		MRs:     mrSvc,
	})

	cliApp := cli.NewApp(cli.Config{
		Version: Version,
		Env:     env,
		Stdin:   stdin,
		Stdout:  stdout,
		Stderr:  stderr,
		Agents:  agentSvc,
		MRs:     mrSvc,
		ServeMCP: func(serveCtx context.Context) error {
			return mcpSrv.Serve(serveCtx, stdin, stdout)
		},
		ExtExec:     deps.ExtExec,
		ExtDiscover: deps.ExtDiscover,
	})

	return cliApp.Run(ctx, args)
}
