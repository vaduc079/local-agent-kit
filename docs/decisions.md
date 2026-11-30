# Decisions

Lasting design decisions, oldest first. Add one when a choice would surprise a new contributor or was argued over: date, decision, rejected alternatives, why.

- **2026-11-27 · Lifecycle only.** lak reports states (`working`, `done`, `blocked`, `exited`, …), never results. The caller reads the agent's output itself.
  Rejected: Returning the last message or the text of a blocker. Why: Keeps lak independent of each harness's output format.
- **2026-11-28 · Toolchain.** TypeScript 7 with `@effect/tsgo` diagnostics, oxlint (not type-aware) with local JS plugins, oxfmt, knip, vitest.
  Rejected: ESLint + typescript-eslint; Biome; dprint. Why: typescript-eslint does not support TypeScript 7; the Oxc tools are fast and match Effect's own setup.
- **2026-11-28 · Dependencies.** Use pnpm (Node and pnpm pinned through mise), exact versions, releases at least 7 days old, never bypassed.
  Rejected: npm; version ranges; bypassing the age gate. Why: Supply-chain risk: the delay gives time for a bad release to be found and pulled.
- **2026-11-28 · Layering.** Pure domain ← `Agents` / `wait` ← `Runtime` and `Harness` interfaces ← adapters ← clients. Only `app/layers.ts` joins `agent/` and `integrations/`. A local lint rule resolves each relative import to its layer and checks one allowed-direction table.
  Rejected: The domain importing clients directly; regex bans on the raw import path. Why: A change in an external tool touches its client only; regexes missed equivalent paths such as `../../integrations/<tool>/`.
- **2026-11-29 · Stateless.** lak keeps no store. The caller keeps agent ids and the `since` cursor; every call reads the runtime.
  Rejected: A SQLite store with `list`, `resume` and parent tracking. Why: Stored state drifted from the runtime in too many ways.
- **2026-11-29 · Runtime-native ids, detected runtime.** Ids are the runtime's own (a Rex block id). The runtime is detected from the environment; an undetected runtime is an error.
  Rejected: Prefixed ids (`rex:…`); a `--runtime` flag. Why: One runtime today; the ids stay meaningful to the runtime's own tools.
- **2026-11-29 · One runtime behind a seam.** Implement Rex only, behind a `Runtime` interface shaped by what the domain needs.
  Rejected: Designing for tmux or other multiplexers now. Why: Rex's API is a preview; the seam keeps it contained without guessing at others.
- **2026-11-29 · Wait = snapshot + event stream.** One long-lived Rex script streams events; each event is judged on its own; the wake rules live in TypeScript only.
  Rejected: 1 s polling; a polling fallback; folding events into a record set; wake rules in Lua. Why: Polling missed short states; folding broke on late and deleted records; one copy of the rules.
- **2026-11-29 · Waiting is CLI only.** MCP offers `new`, `send`, `inspect`, `close`; the caller runs `lak agent wait` in its shell, in the background.
  Rejected: An `agent_wait` MCP tool. Why: Host tool-call timeouts cut long MCP calls short.
- **2026-11-29 · One writer per agent.** This is a caller contract. `send` returns `SEND_UNCERTAIN` once it has started typing and then fails.
  Rejected: A lak lock per agent. Why: A lock brings back state and still races a person typing.
- **2026-11-29 · Hints are typed next steps.** The core returns `NextStep[]`; CLI and MCP each render them. All wording lives in one `HINTS` block, phrased as suggestions and runtime-neutral, except `rexUnreachable`, which names the server to start.
  Rejected: CLI strings for both entry points; hints worded as orders. Why: Same steps, two syntaxes; callers should decide.
- **2026-11-29 · File naming.** PascalCase only when the file exports a binding with exactly that name; otherwise kebab-case.
  Rejected: An exception for `make<Name>` factories. Why: The tree shows at a glance which files define a service or class.

Smaller decisions:

- 2026-11-29: `close` closes the agent's block, not its window.
- 2026-11-29: calls that may cross sessions always pass the session explicitly; agents moved by hand to another session are out of scope.
- 2026-11-29: a caller value passed to an external CLI never reaches it as a flag: positionals go after `--`; a required option value (`--model`) stays an option value; a positional before `--` (the window label) has a schema that rejects a leading dash.
