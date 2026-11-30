# local-agent-kit (lak)

TypeScript 7 + Effect 4 CLI and MCP server that starts CLI agents (claude, codex, pi) in terminal windows and reports their lifecycle. Stateless: every call reads the runtime; the caller keeps ids and the `since` cursor. Past decisions and why: `docs/decisions.md`.

## Commands

- `pnpm check` before every commit: format, lint, typecheck (`@effect/tsgo`), knip, unit tests. Run `pnpm format` first.
- Targeted tests: `pnpm test <file>`. `pnpm test:live` uses the real Rex server; `LAK_LIVE_HARNESS=1` also starts real agents and spends model calls: ask first.
- New unstable Effect module: add it to `allowedUnstableApis` in `tsconfig.json` and say so.
- Dependencies: pnpm only, exact versions, never bypass `minimumReleaseAge`.

## Layout and layers

- `src/agent/domain/`: pure functions and schemas; imports only `domain/` and `shared/`.
- `src/agent/`: `Agents`, `wait`, the `Runtime` and `Harness` interfaces, CLI and MCP tools. Never imports `integrations/`, `app/` or `mcp/`.
- `src/integrations/<tool>/`: `client.ts` / `RexClient.ts` speak the tool's terms and import only their own folder, `shared/` and npm; `agent-*.ts` adapters implement `agent/` interfaces on their own folder's client. No cross-integration imports.
- `src/app/layers.ts` is the only place that joins `agent/` and `integrations/`.
- File names: PascalCase only when the file exports a binding with exactly that name; otherwise kebab-case.
- Lint enforces the layer and file-name rules; fix the import, don't disable the rule.

## Code principles

- Write code a reader can follow top to bottom. Happy path first; use early returns instead of nesting.
- Keep logic in one function unless a part is reused or names a real concept: no helper or abstraction with one caller. Small duplication is fine.
- Name complex conditions with a variable.
- Pick the simplest change that fully solves the problem. No speculative options, layers or compatibility paths.
- Validate unknown input once, at the boundary that owns it, then pass typed values inward. Don't recheck what a schema or type guarantees.
- No `any` in `src/`. Avoid `try/catch`; let Effect carry failures. Rely on inference; annotate exports.
- Comment only why: constraints and surprises.

## Effect

- Sequential effect code uses `Effect.gen` with `yield*`.
- A service is a `Context.Service` class keyed `"lak/<path>/<Name>"`, built with `Layer.effect` or `Layer.succeed`; code reads it with `yield* Name`.
- Expected failures are `Data.TaggedError` classes. Integrations map their own errors to `AgentError` before they reach `agent/`.
- Decode external input with `Schema` at the edge: CLI arguments, MCP arguments, Rex output.
- Run effects only at the entry point (`NodeRuntime.runMain` in `bin.ts`). Never call `Effect.run*` inside Effect code.
- Durations use `Clock.monotonicTimeNanos`; timestamps come from `nowMicros` in `shared/time.ts` and stay canonical UTC. No `Date`, timers or `Math.random` in `src/` (the typecheck rejects them).
- Write new option types inline with `readonly` fields. An optional field that may hold `undefined` is `readonly x?: T | undefined` (`exactOptionalPropertyTypes` is on).

## Caller-facing behaviour

- A caller value passed to an external CLI as a positional goes after `--`. A required option value (`--model <value>`) stays an option value. A positional that must come before `--` (the window label) has a schema that rejects a leading dash. Add a dash-leading case to the test.
- Caller-facing text (tool descriptions, instructions, schema descriptions, CLI help, hints) is runtime-neutral: say "terminal window", not "Rex". The one exception is `HINTS.rexUnreachable`, which names the server the caller must start. Hints are suggestions and all live in `HINTS` in `next-steps.ts`.

## Tests

- Use `it.effect` for new Effect tests and `TestClock` for time. `expect` is the house assertion style.
- Test through the shipped wiring (`rootCommand`, `appLayer`, real `Agents` with fakes from `test/support/`), not a test-only copy. A test must fail when the change is reverted.
- Compare parsed values, not formatted strings; don't pin whitespace.
- One test per behaviour; no duplicate cases.
- Live tests may create sessions on the running Rex server and must clean them up. They stop or remove only servers they started.

## Docs

- README stays short and generic: nothing specific to one machine or setup.
- No test results or live-check notes in git.
- Record a new lasting decision in `docs/decisions.md`: decision, rejected alternatives, why.
