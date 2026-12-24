# local-agent-kit (`lak`)

Zero-dependency Go 1.27 CLI and MCP server that starts CLI agents (`claude`, `codex`, `pi`, `agy`) in terminal windows, reports their lifecycle, and inspects/watches GitLab merge requests and GitHub pull requests. Stateless: every call reads the runtime or forge; the caller keeps ids and `since` cursors.

## Commands

- `make check` before every commit: `gofmt` check, zero third-party dependency check, `go vet ./...`, `go test -race -count=1 ./...`, stripped build (`dist/lak`), and binary size budget (`<= 12 MiB`).
- Format code with `make fmt`.
- Targeted tests: `go test -race -count=1 ./internal/...`.
- Dependencies: **100% Go standard library only** (`go.mod` must have zero `require` directives).

## Architecture, Tiers & Layer Boundaries

- **Tier 1 (in-core Go stdlib):** `agent`, `mr`, `mcp`, `ext` compiled into one stripped binary (`dist/lak`).
- **Tier 2 (`lak-<ext>` sub-binaries):** Isolated external executables discovered in `<dir-of-lak>`, `~/.local/libexec/lak/`, and `$PATH`, dispatched via `syscall.Exec` with mtime+size cached `--lak-manifest` discovery so `lak --help` stays sub-millisecond.
- **Package boundaries** (enforced automatically by `internal/app/architecture_test.go`):
  - `internal/shared/`, `internal/ext/`: stdlib only.
  - `internal/agent/domain/`, `internal/mr/domain/`: pure domain logic; imports ONLY stdlib and `internal/shared`.
  - `internal/agent/`, `internal/mr/`: services and ports (`Runtime`, `Harness`, `Forge`). Never import `internal/integrations/*`, `internal/app`, `internal/cli`, or `internal/mcp`.
  - `internal/integrations/<tool>/`: tool-specific adapters (`rex` with `//go:embed *.lua` 1-spawn commands, `gitlab` and `github` direct HTTP/2 clients, `claude`/`codex`/`pi`/`antigravity` harnesses). No cross-integration imports; never import `internal/app`, `internal/cli`, or `internal/mcp`.
  - `internal/cli/`, `internal/mcp/`: transport adapters. Never import `internal/integrations/*` or `internal/app`.
  - `internal/app/wiring.go`: sole integration wiring point joining integrations, services, CLI, MCP, and extensions.
  - `cmd/lak/main.go`: signal-aware (`SIGINT`, `SIGTERM`) entrypoint calling `app.Run`.

## Performance & Wire Budgets

- Binary size: `dist/lak` `<= 12 MiB` (checked in `make check`).
- MCP `tools/list`: includes compact structural `outputSchema` for codemode/typed clients, keeps `structuredContent` + `content[0].text` + `isError` on `tools/call`, and enforces `<= 6,144 B` serialized `tools/list` payload in `internal/mcp/mcp_test.go`.
- Rex: 1 subprocess spawn per verb (`new`, `inspect`, `close`, `send`, `wait`), bounded 8 KiB stderr ring buffer.
- GitLab/GitHub: direct HTTP/2 GraphQL (+ GitLab REST), parallel pagination, and GitLab concurrency-8 batched + 1024-entry LRU `commitParents`.

## Code Principles

- Write code a reader can follow top to bottom. Happy path first; use early returns instead of nesting.
- Keep logic in one function unless a part is reused or names a real concept: no helper or abstraction with one caller.
- Validate unknown input once, at the boundary that owns it, then pass typed values inward.
- Comment only why: constraints and surprises.
- Never HTML-escape JSON output (`enc.SetEscapeHTML(false)`) so `<text>`, `<id>`, and URLs match JSON wire parity.
- Required JSON slices must be non-nil (`[]T{}`) so they marshal as `[]`, never `null`.

## Caller-Facing Behaviour

- Exit codes: `0` (success/help/version), `1` (domain/runtime/forge errors), `2` (`INVALID_ARGUMENT`), `3` (`agent wait` or `mr watch` `timed_out` with JSON on stdout), `4` (`RUNTIME_UNAVAILABLE` / `FORGE_UNAVAILABLE`).
- CLI `agent` verbs parse flag/argument syntax first, then check `REX_BLOCK` (`DetectRuntime`) before reading stdin or validating domain values; MCP `agent_*` tools check `REX_BLOCK` before decoding arguments. `mr` CLI commands and MCP `merge_request_inspect` work without `REX_BLOCK`.
- Caller-facing text (tool descriptions, instructions, CLI help, hints) stays runtime-neutral ("terminal window", not "Rex"), except `RUNTIME_UNAVAILABLE` hint naming the Rex server.

## Docs

- README stays short and generic: nothing specific to one machine or setup.
- No test results or live-check notes in git.
