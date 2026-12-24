# local-agent-kit (`lak`)

`lak` starts Claude Code, Codex, pi or Antigravity in a new terminal window and reports its lifecycle (`idle`, `working`, `done`, `blocked`, `error`, `exited`, `closed`). It never reads the agent's output; the caller does.

Built as a single static zero-dependency Go 1.27 binary (`.mise.toml`). Agent commands must run inside a Rex terminal (Rex v1.0.2 or later).

## Install

```sh
make build
mkdir -p ~/.local/bin
ln -sf "$PWD/dist/lak" ~/.local/bin/lak   # or: make install
lak --help
```

## Register the MCP server

```sh
pi mcp add lak -- lak mcp
claude mcp add -s user lak -- lak mcp
agy mcp add lak -- lak mcp
```

Codex (`~/.codex/config.toml`):

```toml
[mcp_servers.lak]
command = "lak"
args = ["mcp"]
env_vars = ["REX_BLOCK", "REX_SERVER"]
```

## Use

CLI: `lak agent new|send|wait|inspect|close`. MCP exposes `agent_new`, `agent_send`, `agent_inspect`, `agent_close`, and `merge_request_inspect` (`wait` and `watch` run from the shell).

- `send --submit` sends a message: it pastes the text and presses Enter in one go, and is refused while the agent is blocked at a prompt or has exited. Plain `send` types the text as is, such as an answer to that prompt.
- After `new` or `send`, run `lak agent wait <id> --since <since>` in the background, one per agent.
- A wait returns on a lifecycle change (exit `0`) or times out (default `2h`, JSON on stdout, exit `3`).
- Only one party types into an agent at a time.
- From Codex's shell, `lak agent wait` needs a sandbox that allows network access to reach the Rex socket.

`lak mr inspect|watch <MR or PR URL>` (aliases: `merge-request`, `pr`, `pull-request`) reads GitLab (`gitlab.com`) and GitHub (`github.com`) directly over HTTP/2 with no terminal runtime needed:

- GitLab uses your `glab` token (`GITLAB_TOKEN`, `GITLAB_ACCESS_TOKEN`, `OAUTH_TOKEN`, `glab-cli/config.yml`, or `glab auth status -t`).
- GitHub uses your `gh` token (`GH_TOKEN`, `GITHUB_TOKEN`, `gh/hosts.yml`, or `gh auth token --hostname github.com`).

`inspect` (MCP `merge_request_inspect`) shows state, CI (`ci.pipeline` on GitLab, `ci.checks` on GitHub), reviews, threads and merge verdict; run `lak mr watch <url> --since <since>` in the background to wake on a push, CI result, comment, changes-requested update, merge verdict change, draft toggle, or close.

## Extensions (Tier 2)

Unknown top-level commands `lak <cmd> ...` resolve to `lak-<cmd>` executables in the `lak` binary directory, `~/.local/libexec/lak/`, or `$PATH`, and execute directly via `syscall.Exec`. `lak --help` caches `--lak-manifest` metadata by mtime and size in `$XDG_CACHE_HOME/lak/manifests.json`.

See `lak --help` for the full command list.

## Development

```sh
make check   # gofmt check, zero-dep check, go vet, go test -race, build, binary size <= 12 MiB
make test    # go test -race -count=1 ./...
make build   # stripped binary at dist/lak
```
