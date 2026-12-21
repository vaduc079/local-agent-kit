package cli

import (
	"context"
	"fmt"
)

func (a *App) runMCP(ctx context.Context, args []string) int {
	if hasHelpFlag(args, nil) {
		a.writeHelp(mcpHelp)
		return 0
	}
	if len(args) > 0 {
		return writeInvalidArg(a.stderr, fmt.Sprintf("unexpected argument: %s", args[0]))
	}
	if a.serveMCP == nil {
		return writeAgentError(a.stderr, fmt.Errorf("mcp server not configured"))
	}
	if err := a.serveMCP(ctx); err != nil {
		return writeAgentError(a.stderr, err)
	}
	return 0
}

const mcpHelp = `Serve tools over MCP on stdio.

Usage:
  lak mcp
`
