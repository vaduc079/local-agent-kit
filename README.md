# local-agent-kit (`lak`)

`lak` starts a CLI coding agent (Claude Code, Codex or pi) in a new terminal window and tells the caller when the agent's lifecycle state changes. It does not read the agent's answer; the caller checks the output itself.

`lak` runs only inside a Rex terminal (`REX_BLOCK` set).

## Install

```sh
mise exec -- pnpm install --frozen-lockfile
mise exec -- pnpm build
chmod +x dist/bin.js
ln -sf "$PWD/dist/bin.js" ~/.local/bin/lak   # or any other directory on your PATH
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

Codex, in `~/.codex/config.toml` (Codex passes `REX_BLOCK` and `REX_SERVER` to the server only when listed):

```toml
[mcp_servers.lak]
command = "lak"
args = ["mcp"]
env_vars = ["REX_BLOCK", "REX_SERVER"]
```

Check with `pi mcp list`, `claude mcp list` or `codex mcp list`.

## Use

`lak agent new|send|wait|inspect|close`. The MCP server offers all but `wait`, which always runs as a shell command. `new` and `send` return the agent's `id` and a `since` timestamp.

- Wait with one `lak agent wait <id> --since <since>` per agent. Run it as a background shell command where the harness supports that, else in the foreground.
- A wait returns when the agent reaches a new lifecycle state (such as `done`, `blocked` or `exited`), not with its answer. Read the agent's output yourself.
- Only one party types into an agent at a time: the caller or the user.
- `NOT_FOUND` means the agent's block is closed or the id is wrong.
- Codex: `lak agent wait` needs Codex's shell sandbox to reach the Rex socket. Plain `workspace-write` blocks it; a sandbox with network access allows it.

See `lak --help` for the rest.

## Development

Node and pnpm come from mise (`.mise.toml`). Dependencies are pinned exactly; `pnpm-workspace.yaml` sets `minimumReleaseAge` to 7 days. The unit suite loads pi's real parser, so it needs pi's managed install (`pi` on PATH, or `~/.pi/agent`).

```sh
mise exec -- pnpm lint         # oxlint
mise exec -- pnpm format       # oxfmt (format:check to check only)
mise exec -- pnpm typecheck    # effect-tsgo over src, test, vitest.config.ts
mise exec -- pnpm test         # unit tests (test/unit)
mise exec -- pnpm check        # format:check, lint, typecheck, knip, test
mise exec -- pnpm test:live    # Rex checks against the real Rex server; no agents
LAK_LIVE_HARNESS=1 mise exec -- pnpm test:live harness   # also starts claude, codex and pi (needs pnpm build)
```

See `test/live/README.md` for the live checks.
