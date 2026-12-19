import { NodeServices } from "@effect/platform-node"
import { describe, expect, it } from "@effect/vitest"
import { Console, type Duration, Effect, Fiber, Layer, Result, Sink, Stdio, Stream } from "effect"
import { TestClock } from "effect/testing"
import { agentsLayer } from "../../../src/agent/Agents.js"
import type { DetectedServices } from "../../../src/agent/cli.js"
import { agentError } from "../../../src/agent/domain/errors.js"
import type { RexSnapshot, RuntimeInfo } from "../../../src/agent/domain/model.js"
import { Harnesses } from "../../../src/agent/Harness.js"
import { rootCommand } from "../../../src/app/root-command.js"
import { runCli } from "../../../src/shared/cli.js"
import { makeFakeRuntime, type RuntimeScript } from "../../support/fake-runtime.js"

const AT: RuntimeInfo = { name: "rex", session: "session:S", window: "window:W", block: "block:B" }
const NOW_MS = Date.parse("2026-11-29T10:00:30.000Z")
const NOW = "2026-11-29T10:00:30.000000Z"
const EARLIER = "2026-11-29T10:00:01.000000Z"

const snapshot = (...records: RexSnapshot["records"]) => ({ records, child: { pid: 1 }, last_exit: null })
const IDLE = snapshot()
const DONE = snapshot({ state: "done", updated_at: EARLIER })
const BLOCKED = snapshot({ state: "blocked", kind: "permission", updated_at: EARLIER })

const harnesses = Layer.succeed(Harnesses, {
  get: (name) => ({ name, start: ({ effort, prompt }) => [name, ...(effort === undefined ? [] : [effort]), prompt] }),
})

interface Run {
  readonly script?: RuntimeScript
  readonly detected?: DetectedServices
  readonly stdin?: string | Stream.Stream<Uint8Array>
  readonly advance?: Duration.Input
}

const lak = (args: ReadonlyArray<string>, { script = {}, detected, stdin = "", advance }: Run = {}) =>
  Effect.gen(function* () {
    yield* TestClock.setTime(NOW_MS)
    const fake = makeFakeRuntime(script)
    const out = { stdout: "", stderr: "" }
    const sink = (key: keyof typeof out) => () =>
      Sink.forEach((chunk: string | Uint8Array) => Effect.sync(() => (out[key] += String(chunk))))
    const services =
      detected ??
      Result.succeed({
        callerId: "block:C",
        layer: Layer.provideMerge(agentsLayer, Layer.merge(fake.layer, harnesses)),
      })
    const fiber = yield* runCli(rootCommand(services, {}), args).pipe(
      Effect.provide(
        Layer.merge(
          NodeServices.layer,
          Stdio.layerTest({
            stdout: sink("stdout"),
            stderr: sink("stderr"),
            stdin: typeof stdin === "string" ? Stream.make(new TextEncoder().encode(stdin)) : stdin,
          }),
        ),
      ),
      // Help, version and the wizard write through Console, not Stdio.
      Effect.provideService(Console.Console, {
        ...console,
        log: (...a: ReadonlyArray<unknown>) => (out.stdout += `${a.join(" ")}\n`),
        error: (...a: ReadonlyArray<unknown>) => (out.stderr += `${a.join(" ")}\n`),
      }),
      Effect.forkChild,
    )
    if (advance !== undefined) yield* TestClock.adjust(advance)
    const exit = yield* Fiber.join(fiber)
    return { exit, ...out, calls: fake.calls }
  })

const json = (line: string) => {
  expect(line.endsWith("\n") && line.indexOf("\n") === line.length - 1).toBe(true)
  return JSON.parse(line)
}

describe("lak agent", () => {
  it.effect("inspect prints one JSON line with CLI hints and exits 0", () =>
    lak(["agent", "inspect", "block:B"], { script: { locate: [AT], read: [IDLE] } }).pipe(
      Effect.map(({ exit, stdout, stderr }) => {
        expect({ exit, stderr }).toEqual({ exit: 0, stderr: "" })
        expect(json(stdout)).toEqual({
          id: "block:B",
          runtime: AT,
          state: "idle",
          state_at: null,
          hints: [
            "To wait until it finishes its turn or needs input, you can run this in the background:",
            `lak agent wait block:B --since ${NOW}`,
          ],
        })
      }),
    ),
  )

  it.effect("wait that wakes on done exits 0, with Say and Run hints in CLI syntax", () =>
    lak(["agent", "wait", "block:B"], {
      script: {
        locate: [AT],
        watch: [{ events: [{ type: "snapshot", ...DONE }], ending: "open" }],
      },
    }).pipe(
      Effect.map(({ exit, stdout }) => {
        expect(exit).toBe(0)
        expect(json(stdout)).toMatchObject({
          status: "woke",
          reason: "done",
          hints: [
            "You can check its output.",
            "To send a follow-up, you can run:",
            "lak agent send block:B --submit -- <text>",
            "To close it, you can run:",
            "lak agent close block:B",
          ],
        })
      }),
    ),
  )

  it.effect("wait that times out exits 3, and a null since drops --since from the hint", () =>
    lak(["agent", "wait", "block:B", "--timeout", "90s"], {
      script: { locate: [AT], watch: [{ events: [], ending: "open" }] },
      advance: "90 seconds",
    }).pipe(
      Effect.map(({ exit, stdout }) => {
        expect(exit).toBe(3)
        expect(json(stdout)).toMatchObject({
          status: "timed_out",
          since: null,
          hints: ["It has not finished yet. To keep waiting, you can run:", "lak agent wait block:B"],
        })
      }),
    ),
  )

  it.effect.each([
    { name: "-- argument", args: ["--", "--help -x"], stdin: "" },
    { name: "stdin, without its trailing newline", args: [], stdin: "--help -x\n" },
  ])("send --submit submits a dash-leading message from $name", ({ args, stdin }) =>
    lak(["agent", "send", "block:B", "--submit", ...args], {
      script: { locate: [AT], read: [IDLE], submitText: [undefined] },
      stdin,
    }).pipe(
      Effect.map(({ exit, stdout, calls }) => {
        expect(exit).toBe(0)
        expect(calls.find((c) => c.method === "submitText")?.args).toEqual([AT, "--help -x"])
        expect(json(stdout)).toEqual({
          id: "block:B",
          since: NOW,
          hints: [
            "To wait until it finishes its turn or needs input, you can run this in the background:",
            `lak agent wait block:B --since ${NOW}`,
          ],
        })
      }),
    ),
  )

  it.effect(
    "send without --submit types a dash-leading answer as is, without reading its state or pressing Enter",
    () =>
      lak(["agent", "send", "block:B", "--", "-1"], { script: { locate: [AT], typeText: [undefined] } }).pipe(
        Effect.map(({ exit, stdout, calls }) => {
          expect(exit).toBe(0)
          expect(calls).toEqual([
            { method: "locate", args: ["block:B"] },
            { method: "typeText", args: [AT, "-1"] },
          ])
          expect(json(stdout)).toEqual({
            id: "block:B",
            since: NOW,
            hints: [
              "To wait until it finishes its turn or needs input, you can run this in the background:",
              `lak agent wait block:B --since ${NOW}`,
            ],
          })
        }),
      ),
  )

  it.effect("new resolves a relative --cwd against the process's cwd", () =>
    lak(["agent", "new", "--harness", "pi", "--model", "m", "--cwd", "sub", "--", "-p"], {
      script: { locate: [AT], launch: [AT] },
    }).pipe(
      Effect.map(({ exit, calls }) => {
        expect(exit).toBe(0)
        expect(calls.find((c) => c.method === "launch")?.args).toEqual([
          { session: "session:S", cwd: `${process.cwd()}/sub`, label: "pi", argv: ["pi", "-p"] },
        ])
      }),
    ),
  )

  it.effect("new forwards --effort to the harness", () =>
    lak(["agent", "new", "--harness", "pi", "--model", "m", "--effort", "high", "--", "-p"], {
      script: { locate: [AT], launch: [AT] },
    }).pipe(
      Effect.map(({ exit, calls }) => {
        expect(exit).toBe(0)
        expect(calls.find((c) => c.method === "launch")?.args).toEqual([
          { session: "session:S", cwd: process.cwd(), label: "pi", argv: ["pi", "high", "-p"] },
        ])
      }),
    ),
  )

  it.effect.each([
    { args: ["--help"], text: "Start, message, wait on, inspect and close CLI agents." },
    { args: ["--help"], text: /^[ \t]*mcp[ \t]+Serve tools over MCP on stdio\.$/mu },
    { args: ["agent", "new", "--help"], text: "Start a CLI agent with a first prompt in a new terminal window." },
    { args: ["agent", "close", "--help"], text: "Close an agent's terminal, which ends its CLI." },
    { args: ["--version"], text: "0.0.0" },
    { args: ["agent", "send", "--help"], text: "stdin is read to EOF and one trailing newline is dropped" },
  ])("$args prints text and exits 0", ({ args, text }) =>
    lak(args).pipe(
      Effect.map(({ exit, stdout, stderr }) => {
        expect({ exit, stderr }).toEqual({ exit: 0, stderr: "" })
        expect(stdout).toMatch(text)
      }),
    ),
  )

  it.effect.each([
    { bare: [], help: ["--help"] },
    { bare: ["agent"], help: ["agent", "--help"] },
  ])("$bare with no subcommand prints the same help as $help and exits 0", ({ bare, help }) =>
    Effect.all([lak(bare), lak(help)]).pipe(
      Effect.map(([implicit, requested]) => {
        expect({ exit: implicit.exit, stderr: implicit.stderr }).toEqual({ exit: 0, stderr: "" })
        expect(implicit.stdout).toContain("USAGE")
        expect(implicit.stdout).toBe(requested.stdout)
      }),
    ),
  )

  describe("errors: one JSON line on stderr, nothing on stdout, and the outcome's exit code", () => {
    it.effect.each([
      {
        name: "BLOCKED",
        args: ["send", "block:B", "--submit", "--", "hi"],
        script: { locate: [AT], read: [BLOCKED] },
        exit: 1,
        hints: [
          "It is blocked at a prompt (permission), so submitting a message is refused. Read the prompt in its terminal and type the answer:",
          "lak agent send block:B -- <text>",
          "To wait until it moves on, you can run:",
          `lak agent wait block:B --since ${EARLIER}`,
        ],
      },
      {
        name: "RUNTIME_UNAVAILABLE",
        args: ["close", "block:B"],
        script: { close: [agentError({ code: "RUNTIME_UNAVAILABLE" }, "rex exit 4")] },
        exit: 4,
        hints: ["The Rex server is not reachable; lak never starts it."],
      },
      {
        name: "NOT_FOUND",
        args: ["close", "block:B"],
        script: { close: [{ gone: true } as const] },
        exit: 1,
        hints: [],
      },
      { name: "INVALID_ARGUMENT", args: ["new", "--bogus"], script: {}, exit: 2, hints: [] },
      { name: "INVALID_ARGUMENT", args: ["wait", "block:B", "--timeout", "2"], script: {}, exit: 2, hints: [] },
      { name: "INVALID_ARGUMENT", args: ["new", "--harness", "pi", "--", "hi"], script: {}, exit: 2, hints: [] },
      { name: "INVALID_ARGUMENT", args: ["send", "block:B"], script: {}, exit: 2, hints: [] },
      {
        name: "NOT_FOUND",
        args: ["send", "block:B", "--", "1"],
        script: { locate: [{ gone: true } as const] },
        exit: 1,
        hints: [],
      },
      {
        name: "INVALID_ARGUMENT",
        args: ["new", "--harness", "pi", "--model", "m", "--cwd", "", "--", "hi"],
        script: {},
        exit: 2,
        hints: [],
      },
      {
        name: "INVALID_ARGUMENT",
        args: ["new", "--harness", "pi", "--model", "m", "--effort", "", "--", "hi"],
        script: {},
        exit: 2,
        hints: [],
      },
      {
        name: "INVALID_ARGUMENT",
        args: ["new", "--harness", "pi", "--model", "m", "--label=-x", "--", "hi"],
        script: {},
        exit: 2,
        hints: [],
      },
    ])("$name for $args", ({ name, args, script, exit, hints }) =>
      lak(["agent", ...args], { script }).pipe(
        Effect.map((r) => {
          expect({ exit: r.exit, stdout: r.stdout }).toEqual({ exit, stdout: "" })
          expect(json(r.stderr)).toEqual({ code: name, message: expect.any(String), hints })
        }),
      ),
    )

    it.effect.each([{ args: ["--wizard"] }, { args: ["--completions", "zsh"] }])(
      "INVALID_ARGUMENT for global flag $args",
      ({ args }) =>
        lak(args).pipe(
          Effect.map(({ exit, stdout, stderr }) => {
            expect({ exit, stdout }).toEqual({ exit: 2, stdout: "" })
            expect(json(stderr)).toMatchObject({ code: "INVALID_ARGUMENT", hints: [] })
          }),
        ),
    )

    it.effect.each([
      { args: ["inspect", "block:x"], stdin: "" },
      { args: ["send", "block:x"], stdin: Stream.never },
    ])("RUNTIME_NOT_DETECTED for $args exits 1 with no hints, before reading stdin", ({ args, stdin }) =>
      lak(["agent", ...args], {
        detected: Result.fail(agentError({ code: "RUNTIME_NOT_DETECTED" }, "no runtime")),
        stdin,
      }).pipe(
        Effect.map(({ exit, stdout, stderr }) => {
          expect({ exit, stdout }).toEqual({ exit: 1, stdout: "" })
          expect(json(stderr)).toEqual({ code: "RUNTIME_NOT_DETECTED", message: "no runtime", hints: [] })
        }),
      ),
    )
  })
})
