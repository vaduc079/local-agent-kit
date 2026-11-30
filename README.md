# local-agent-kit (`lak`)

`lak` starts Claude Code, Codex or pi in a new terminal window and reports its lifecycle changes. It never reads the agent's output; the caller does.

Agent commands need a Rex terminal (`REX_BLOCK` set).

## Install

Run from the checkout you keep. `~/.local/bin` must be on your `PATH` (or use another directory that is), and so must `node` and `rex` for your harness.

```sh
mise exec -- pnpm install --frozen-lockfile
mise exec -- pnpm build
chmod +x dist/bin.js
mkdir -p ~/.local/bin
ln -sf "$PWD/dist/bin.js" ~/.local/bin/lak
lak --help
```

## Register the MCP server

pi:

```sh
pi mcp add lak -- lak mcp
```

Claude Code:

```sh
claude mcp add -s user lak -- lak mcp
```

Codex, in `~/.codex/config.toml`:

```toml
[mcp_servers.lak]
command = "lak"
args = ["mcp"]
env_vars = ["REX_BLOCK", "REX_SERVER"]
```

Check with `pi mcp list`, `claude mcp list` or `codex mcp list`.

## Use

CLI: `lak agent new|send|wait|inspect|close`. MCP offers all but `wait`, which runs from the shell.

- Use the `id` and `since` from `new` or `send` to run one `lak agent wait <id> --since <since>` per agent, in the background if your harness supports it.
- A wait returns on a lifecycle event such as `done`, `blocked` or `exited`, or times out.
- Only one party types into an agent at a time: the caller or the user.
- `NOT_FOUND` from `send`, `inspect` or `close` means the agent's block is closed or the id is wrong.
- In Codex, `lak agent wait` needs sandbox network access to reach the Rex socket; plain `workspace-write` blocks it.

See `lak --help` for the rest.

## Development

Unit tests need pi's managed install (`pi` on `PATH`, or `~/.pi/agent`).

```sh
mise exec -- pnpm lint
mise exec -- pnpm format       # format:check to check only
mise exec -- pnpm typecheck
mise exec -- pnpm test         # unit tests
mise exec -- pnpm check        # format:check, lint, typecheck, knip, test
mise exec -- pnpm test:live    # checks against the real Rex server; no agents
LAK_LIVE_HARNESS=1 mise exec -- pnpm test:live harness   # also starts claude, codex and pi (needs pnpm build)
```

See `test/live/README.md` for the live checks.
