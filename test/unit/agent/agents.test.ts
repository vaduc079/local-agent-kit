import { describe, expect, it } from "@effect/vitest"
import { Effect, Layer } from "effect"
import { TestClock } from "effect/testing"
import { Agents, agentsLayer, type AgentsShape } from "../../../src/agent/Agents.js"
import { agentError } from "../../../src/agent/domain/errors.js"
import type { RexRead } from "../../../src/agent/domain/derive-state.js"
import type { RexSnapshot } from "../../../src/agent/domain/model.js"
import { Harnesses } from "../../../src/agent/Harness.js"
import { Runtime, type RuntimeShape } from "../../../src/agent/Runtime.js"
import { makeFakeRuntime, type RuntimeScript } from "../../support/fake-runtime.js"

const CALLER = { name: "rex", session: "session:C", window: "window:C", block: "block:C" } as const
const AT = { name: "rex", session: "session:S", window: "window:W", block: "block:B" } as const
const GONE = { gone: true } as const

const NOW_MS = Date.parse("2026-11-28T01:15:02.120Z")
const NOW = "2026-11-28T01:15:02.120000Z"
const EARLIER = "2026-11-28T01:10:00.000000Z"
const AFTER_FIRST_READ = "2026-11-28T01:15:07.120000Z"

const snapshot = (...records: RexSnapshot["records"]): RexRead => ({
  records,
  child: { pid: 1 },
  last_exit: null,
})
const IDLE = snapshot()
const WORKING = snapshot({ state: "working", updated_at: EARLIER })
const DONE = snapshot({ state: "done", updated_at: EARLIER, app: "pi", msg: "finished" })
const BLOCKED = snapshot({ state: "blocked", kind: "permission", updated_at: EARLIER })
const EXITED: RexRead = { records: [], child: null, last_exit: { exit_code: 3 } }

const harnesses = Layer.succeed(Harnesses, {
  get: (name) => ({ name, start: ({ model, prompt }) => [name, model, prompt] }),
})

/** Runs `use` with the clock at `NOW`. `slow` makes a Runtime method take 5 s before it acts. */
const withAgents = <A, E>(
  script: RuntimeScript,
  use: (agents: AgentsShape) => Effect.Effect<A, E>,
  slow: ReadonlyArray<"launch" | "typeText" | "read"> = [],
) => {
  const fake = makeFakeRuntime(script)
  const after5s = TestClock.adjust("5 seconds")
  const runtime: RuntimeShape = {
    ...fake.runtime,
    ...(slow.includes("launch") && { launch: (i) => Effect.andThen(after5s, fake.runtime.launch(i)) }),
    ...(slow.includes("typeText") && { typeText: (a, t) => Effect.andThen(after5s, fake.runtime.typeText(a, t)) }),
    ...(slow.includes("read") && { read: (a) => Effect.andThen(after5s, fake.runtime.read(a)) }),
  }
  return Effect.gen(function* () {
    yield* TestClock.setTime(NOW_MS)
    const result = yield* use(yield* Agents)
    return { result, calls: fake.calls, methods: fake.calls.map((c) => c.method) }
  }).pipe(Effect.provide(Layer.provide(agentsLayer, Layer.mergeAll(Layer.succeed(Runtime, runtime), harnesses))))
}

const runtimeError = agentError({ code: "RUNTIME_ERROR" }, "rex send failed")
const newInput = { harness: "pi", model: "m", prompt: "hello" } as const

describe("new", () => {
  it.effect("locates the caller's session, reads the clock before launch, and returns the runtime", () =>
    withAgents(
      { locate: [CALLER], launch: [AT] },
      (agents) => agents.new("block:C", { ...newInput, label: "worker", cwd: "/work" }),
      ["launch"],
    ).pipe(
      Effect.map(({ result, calls }) => {
        expect(calls).toEqual([
          { method: "locate", args: ["block:C"] },
          {
            method: "launch",
            args: [{ session: "session:C", cwd: "/work", label: "worker", argv: ["pi", "m", "hello"] }],
          },
        ])
        expect(result).toMatchObject({ id: "block:B", runtime: AT, since: NOW })
        expect(result.next).toMatchObject([{ _tag: "Run", verb: "wait", id: "block:B", since: NOW }])
      }),
    ),
  )

  it.effect("defaults the label to the harness name and the cwd to the process's", () =>
    withAgents({ locate: [CALLER], launch: [AT] }, (agents) => agents.new("block:C", newInput)).pipe(
      Effect.map(({ calls }) => {
        expect(calls[1]?.args).toEqual([expect.objectContaining({ label: "pi", cwd: process.cwd() })])
      }),
    ),
  )

  it.effect("fails NOT_FOUND without launching when the caller's block is gone", () =>
    withAgents({ locate: [GONE] }, (agents) => Effect.flip(agents.new("block:C", newInput))).pipe(
      Effect.map(({ result, methods }) => {
        expect(result.code).toBe("NOT_FOUND")
        expect(methods).toEqual(["locate"])
      }),
    ),
  )

  it.effect("passes a launch RUNTIME_ERROR through, with its session and label hint", () => {
    const launched = agentError(
      { code: "RUNTIME_ERROR", launched: { session: "session:C", label: "pi" } },
      "undecodable launch output: 'oops' (the agent may have started in session session:C as pi)",
    )
    return withAgents({ locate: [CALLER], launch: [launched] }, (agents) =>
      Effect.flip(agents.new("block:C", newInput)),
    ).pipe(
      Effect.map(({ result }) => {
        expect({ code: result.code, message: result.message, next: result.next }).toEqual({
          code: "RUNTIME_ERROR",
          message: launched.message,
          next: [{ _tag: "Say", text: expect.stringMatching(/session:C.*pi/u) }],
        })
      }),
    )
  })
})

describe("send", () => {
  it.effect("types, re-reads, presses Enter, and returns the clock read after the state check, before typing", () =>
    withAgents(
      { locate: [AT], read: [WORKING, WORKING], typeText: [undefined], pressEnter: [undefined] },
      (agents) => agents.send({ id: "block:B", message: "-n hi" }),
      ["read", "typeText"],
    ).pipe(
      Effect.map(({ result, calls }) => {
        expect(calls).toEqual([
          { method: "locate", args: ["block:B"] },
          { method: "read", args: [AT] },
          { method: "typeText", args: [AT, "-n hi"] },
          { method: "read", args: [AT] },
          { method: "pressEnter", args: [AT] },
        ])
        expect(result).toMatchObject({ id: "block:B", since: AFTER_FIRST_READ })
        expect(result.next).toMatchObject([{ _tag: "Run", verb: "wait", id: "block:B", since: AFTER_FIRST_READ }])
      }),
    ),
  )

  describe("refuses before typing", () => {
    it.effect.each([
      { name: "locate gone", script: { locate: [GONE] }, code: "NOT_FOUND" },
      { name: "read gone", script: { locate: [AT], read: [GONE] }, code: "NOT_FOUND" },
      {
        name: "read exits 3 after locate",
        script: { locate: [AT], read: [agentError({ code: "NOT_FOUND" }, "rex exit 3")] },
        code: "NOT_FOUND",
      },
    ] as const)("$name → $code", ({ script, code }) =>
      withAgents(script, (agents) => Effect.flip(agents.send({ id: "block:B", message: "hi" }))).pipe(
        Effect.map(({ result, methods }) => {
          expect(result.code).toBe(code)
          expect(methods).not.toContain("typeText")
          expect(methods).not.toContain("pressEnter")
        }),
      ),
    )

    it.effect("blocked → BLOCKED, pointing to type, then a wait from the blocked record's time", () =>
      withAgents({ locate: [AT], read: [BLOCKED] }, (agents) =>
        Effect.flip(agents.send({ id: "block:B", message: "hi" })),
      ).pipe(
        Effect.map(({ result, methods }) => {
          expect(result.code).toBe("BLOCKED")
          expect(result.next).toMatchObject([
            { _tag: "Run", verb: "type", id: "block:B" },
            { _tag: "Run", verb: "wait", id: "block:B", since: EARLIER },
          ])
          expect(methods).not.toContain("typeText")
          expect(methods).not.toContain("pressEnter")
        }),
      ),
    )

    it.effect("exited → NOT_LIVE, pointing to close", () =>
      withAgents({ locate: [AT], read: [EXITED] }, (agents) =>
        Effect.flip(agents.send({ id: "block:B", message: "hi" })),
      ).pipe(
        Effect.map(({ result, methods }) => {
          expect(result.code).toBe("NOT_LIVE")
          expect(result.next).toMatchObject([{ _tag: "Run", verb: "close", id: "block:B" }])
          expect(methods).not.toContain("typeText")
          expect(methods).not.toContain("pressEnter")
        }),
      ),
    )
  })

  describe("SEND_UNCERTAIN after typing, with no Enter", () => {
    it.effect("failed typing", () =>
      withAgents({ locate: [AT], read: [IDLE], typeText: [runtimeError] }, (agents) =>
        Effect.flip(agents.send({ id: "block:B", message: "hi" })),
      ).pipe(
        Effect.map(({ result, methods }) => {
          expect(result.code).toBe("SEND_UNCERTAIN")
          expect(result.next).toMatchObject([{ _tag: "Say" }, { _tag: "Run", verb: "inspect", id: "block:B" }])
          expect(methods).not.toContain("pressEnter")
        }),
      ),
    )

    it.effect.each([
      { name: "blocked", reread: BLOCKED },
      { name: "exited", reread: EXITED },
      { name: "gone", reread: GONE },
      { name: "failed", reread: runtimeError },
    ] as const)("re-read $name", ({ reread }) =>
      withAgents({ locate: [AT], read: [IDLE, reread], typeText: [undefined] }, (agents) =>
        Effect.flip(agents.send({ id: "block:B", message: "hi" })),
      ).pipe(
        Effect.map(({ result, methods }) => {
          expect(result.code).toBe("SEND_UNCERTAIN")
          expect(methods).not.toContain("pressEnter")
        }),
      ),
    )
  })

  it.effect("a failed Enter is SEND_UNCERTAIN", () =>
    withAgents({ locate: [AT], read: [IDLE], typeText: [undefined], pressEnter: [runtimeError] }, (agents) =>
      Effect.flip(agents.send({ id: "block:B", message: "hi" })),
    ).pipe(
      Effect.map(({ result, methods }) => {
        expect(result.code).toBe("SEND_UNCERTAIN")
        expect(result.message).toContain("could not be confirmed")
        expect(result.message).not.toContain("not submitted")
        expect(result.message).toContain("rex send failed")
        expect(result.next).toMatchObject([{ _tag: "Say" }, { _tag: "Run", verb: "inspect", id: "block:B" }])
        expect(methods).toContain("pressEnter")
      }),
    ),
  )
})

describe("inspect", () => {
  it.effect("returns the picked record's app and msg, with the runtime and next steps", () =>
    withAgents({ locate: [AT], read: [DONE] }, (agents) => agents.inspect({ id: "block:B" })).pipe(
      Effect.map(({ result }) => {
        expect(result).toMatchObject({
          id: "block:B",
          runtime: AT,
          state: "done",
          state_at: EARLIER,
          app: "pi",
          msg: "finished",
        })
        expect(result.next).toMatchObject([
          { _tag: "Say" },
          { _tag: "Run", verb: "send", id: "block:B" },
          { _tag: "Run", verb: "close", id: "block:B" },
        ])
      }),
    ),
  )

  it.effect("working: the wait step carries the clock read before the state read", () =>
    withAgents({ locate: [AT], read: [WORKING] }, (agents) => agents.inspect({ id: "block:B" }), ["read"]).pipe(
      Effect.map(({ result }) => {
        expect(result).toMatchObject({ state: "working", state_at: EARLIER })
        expect(result.next).toMatchObject([{ _tag: "Run", verb: "wait", id: "block:B", since: NOW }])
      }),
    ),
  )

  it.effect("blocked: kind, type, and a wait from the blocked record's time", () =>
    withAgents({ locate: [AT], read: [BLOCKED] }, (agents) => agents.inspect({ id: "block:B" })).pipe(
      Effect.map(({ result }) => {
        expect(result).toMatchObject({ state: "blocked", kind: "permission", state_at: EARLIER })
        expect(result.next).toMatchObject([
          { _tag: "Run", verb: "type", id: "block:B" },
          { _tag: "Run", verb: "wait", id: "block:B", since: EARLIER },
        ])
      }),
    ),
  )

  it.effect("exited: exit code with no time, and a close step", () =>
    withAgents({ locate: [AT], read: [EXITED] }, (agents) => agents.inspect({ id: "block:B" })).pipe(
      Effect.map(({ result }) => {
        expect(result).toMatchObject({ state: "exited", exit_code: 3, state_at: null })
        expect(result.next).toMatchObject([{ _tag: "Say" }, { _tag: "Run", verb: "close", id: "block:B" }])
      }),
    ),
  )

  it.effect.each([
    { name: "locate gone", script: { locate: [GONE] } },
    { name: "read gone", script: { locate: [AT], read: [GONE] } },
    {
      name: "read exits 3 after locate",
      script: { locate: [AT], read: [agentError({ code: "NOT_FOUND" }, "exit 3")] },
    },
  ] as const)("$name → NOT_FOUND", ({ script }) =>
    withAgents(script, (agents) => Effect.flip(agents.inspect({ id: "block:B" }))).pipe(
      Effect.map(({ result }) => {
        expect(result.code).toBe("NOT_FOUND")
        expect(result.next).toEqual([])
      }),
    ),
  )
})

describe("close", () => {
  it.effect("closes by id alone and has no next steps", () =>
    withAgents({ close: [undefined] }, (agents) => agents.close({ id: "block:B" })).pipe(
      Effect.map(({ result, calls }) => {
        expect(calls).toEqual([{ method: "close", args: ["block:B"] }])
        expect(result).toEqual({ id: "block:B", next: [] })
      }),
    ),
  )

  it.effect("a block the runtime reports gone is NOT_FOUND, with the same message as send and inspect", () =>
    withAgents({ close: [GONE], locate: [GONE] }, (agents) =>
      Effect.all([Effect.flip(agents.close({ id: "block:B" })), Effect.flip(agents.inspect({ id: "block:B" }))]),
    ).pipe(
      Effect.map(({ result: [close, inspect], methods }) => {
        expect(methods).toEqual(["close", "locate"])
        expect(close.code).toBe("NOT_FOUND")
        expect(close.message).toBe(inspect.message)
        expect(close.next).toEqual([])
      }),
    ),
  )
})
