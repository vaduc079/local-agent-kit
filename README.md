# local-agent-kit (`lak`)

`lak` starts Claude Code, Codex or pi in a new terminal window and reports its lifecycle, such as `working`, `done`, `blocked` or `exited`. It never reads the agent's output; the caller does.

Needs Node 26 and pnpm 12 (`.mise.toml`). Agent commands must run inside a Rex terminal.

## Install

```sh
pnpm install --frozen-lockfile
pnpm build
mkdir -p ~/.local/bin
ln -sf "$PWD/dist/bin.js" ~/.local/bin/lak   # any directory on your PATH works
lak --help
```

## Register the MCP server

```sh
pi mcp add lak -- lak mcp
claude mcp add -s user lak -- lak mcp
```

Codex (`~/.codex/config.toml`):

```toml
[mcp_servers.lak]
command = "lak"
args = ["mcp"]
env_vars = ["REX_BLOCK", "REX_SERVER"]
```

## Use

CLI: `lak agent new|send|type|wait|inspect|close`. MCP offers all but `wait`, which runs from the shell.

- After `new`, `send` or `type`, run `lak agent wait <id> --since <since>` in the background, one per agent.
- A wait returns on a lifecycle change or times out (default 2h).
- Only one party types into an agent at a time.
- From Codex's shell, `lak agent wait` needs a sandbox that allows network access, to reach the Rex socket.

`lak mr inspect|watch <gitlab.com MR URL>` (alias `merge-request`) reads a merge request through a logged-in `glab`, with no terminal runtime needed. `inspect` (MCP `mr_inspect`) shows its state, pipeline, threads and merge verdict; run `lak mr watch <url> --since <since>` in the background to be woken on a push, pipeline result, comment, merge verdict change, draft toggle or close.

See `lak --help` for the rest.

## Development

```sh
pnpm check                                  # format, lint, typecheck, knip, unit tests
pnpm test:live                              # against the real Rex server; starts no agents
LAK_LIVE_HARNESS=1 pnpm test:live harness   # also starts claude, codex and pi (spends model calls; run pnpm build first)
```
