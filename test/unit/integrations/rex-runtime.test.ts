import { describe, expect } from "vitest"
import { it } from "@effect/vitest"
import { Effect, Layer, Stream } from "effect"
import { Runtime } from "../../../src/agent/Runtime.js"
import { rexRuntimeLayer } from "../../../src/integrations/rex/agent-runtime.js"
import { RexError, type RexClientShape } from "../../../src/integrations/rex/RexClient.js"
import { makeFakeRexClient } from "../../support/fake-rex-client.js"

const AT = { name: "rex", session: "session:S", window: "window:W", block: "block:B" } as const

const withRuntime = <A, E>(
  impl: Partial<RexClientShape>,
  use: (runtime: typeof Runtime.Service) => Effect.Effect<A, E>,
) => {
  const fake = makeFakeRexClient(impl)
  const run = Effect.gen(function* () {
    return yield* use(yield* Runtime)
  }).pipe(Effect.provide(Layer.provide(rexRuntimeLayer, fake.layer)))
  return Effect.map(run, (result) => ({ result, calls: fake.calls }))
}

const rexError = (kind: RexError["kind"]) => new RexError({ kind, message: `${kind} message` })

describe("locate", () => {
  it.effect("returns the block's session and window, keeping the id as the block", () =>
    Effect.gen(function* () {
      const { result, calls } = yield* withRuntime(
        { blockInspect: () => Effect.succeed({ session_id: "session:S", window_id: "window:W" }) },
        (runtime) => runtime.locate("block:B"),
      )
      expect(result).toEqual(AT)
      expect(calls).toEqual([{ method: "blockInspect", args: ["block:B"] }])
    }),
  )

  it.effect("maps rex exit 3 to gone", () =>
    Effect.gen(function* () {
      const { result } = yield* withRuntime({ blockInspect: () => Effect.fail(rexError("not_found")) }, (runtime) =>
        runtime.locate("block:B"),
      )
      expect(result).toEqual({ gone: true })
    }),
  )

  it.effect("fails RUNTIME_UNAVAILABLE when rex cannot be reached", () =>
    Effect.gen(function* () {
      const { result } = yield* withRuntime({ blockInspect: () => Effect.fail(rexError("unavailable")) }, (runtime) =>
        Effect.flip(runtime.locate("block:B")),
      )
      expect(result.code).toBe("RUNTIME_UNAVAILABLE")
    }),
  )
})

describe("error mapping", () => {
  it.effect.each([
    { kind: "not_found", code: "NOT_FOUND" },
    { kind: "unavailable", code: "RUNTIME_UNAVAILABLE" },
    { kind: "failed", code: "RUNTIME_ERROR" },
  ] as const)("read maps $kind to $code and keeps the message", ({ kind, code }) =>
    Effect.gen(function* () {
      const { result } = yield* withRuntime({ readState: () => Effect.fail(rexError(kind)) }, (runtime) =>
        Effect.flip(runtime.read(AT)),
      )
      expect({ code: result.code, message: result.message }).toEqual({ code, message: `${kind} message` })
    }),
  )

  it.effect("watch maps a failing stream the same way", () =>
    Effect.gen(function* () {
      const { result } = yield* withRuntime({ watchBlock: () => Stream.fail(rexError("not_found")) }, (runtime) =>
        Effect.flip(Stream.runDrain(runtime.watch(AT))),
      )
      expect(result.code).toBe("NOT_FOUND")
    }),
  )
})

describe("read, watch, typeText, submitText", () => {
  it.effect("read passes the block's session and id and returns gone as is", () =>
    Effect.gen(function* () {
      const { result, calls } = yield* withRuntime({ readState: () => Effect.succeed({ gone: true }) }, (runtime) =>
        runtime.read(AT),
      )
      expect(result).toEqual({ gone: true })
      expect(calls).toEqual([{ method: "readState", args: ["session:S", "block:B"] }])
    }),
  )

  it.effect("watch streams the client's observations", () =>
    Effect.gen(function* () {
      const { result, calls } = yield* withRuntime(
        { watchBlock: () => Stream.make({ type: "closed" as const }) },
        (runtime) => Stream.runCollect(runtime.watch(AT)),
      )
      expect(result).toEqual([{ type: "closed" }])
      expect(calls).toEqual([{ method: "watchBlock", args: ["session:S", "block:B"] }])
    }),
  )

  it.effect("typeText sends the text and submitText submits it", () =>
    Effect.gen(function* () {
      const { calls } = yield* withRuntime({ sendText: () => Effect.void, submitText: () => Effect.void }, (runtime) =>
        Effect.andThen(runtime.typeText(AT, "hello"), runtime.submitText(AT, "bye")),
      )
      expect(calls).toEqual([
        { method: "sendText", args: ["session:S", "block:B", "hello"] },
        { method: "submitText", args: ["session:S", "block:B", "bye"] },
      ])
    }),
  )
})

describe("launch", () => {
  const input = { session: "session:S", cwd: "/work", label: "task", argv: ["pi", "hi"] }
  const created = { window_id: "window:W", block_id: "block:B" }

  it.effect("starts the window, mutes it, and returns the new block's location", () =>
    Effect.gen(function* () {
      const { result, calls } = yield* withRuntime(
        { windowNew: () => Effect.succeed(created), muteWindow: () => Effect.void },
        (runtime) => runtime.launch(input),
      )
      expect(result).toEqual(AT)
      expect(calls).toEqual([
        { method: "windowNew", args: [input] },
        { method: "muteWindow", args: ["session:S", "window:W"] },
      ])
    }),
  )

  it.effect("still succeeds when muting fails", () =>
    Effect.gen(function* () {
      const { result } = yield* withRuntime(
        { windowNew: () => Effect.succeed(created), muteWindow: () => Effect.fail(rexError("failed")) },
        (runtime) => runtime.launch(input),
      )
      expect(result).toEqual(AT)
    }),
  )

  it.effect.each(["not_found", "unavailable", "failed"] as const)(
    "a %s failure of window new says the agent may have started",
    (kind) =>
      Effect.gen(function* () {
        const { result } = yield* withRuntime(
          { windowNew: () => Effect.fail(new RexError({ kind, message: "undecodable output; stdout: oops" })) },
          (runtime) => Effect.flip(runtime.launch(input)),
        )
        expect(result.code).toBe("RUNTIME_ERROR")
        expect(result.message).toBe(
          "undecodable output; stdout: oops (the agent may have started in session session:S as task)",
        )
        expect(result.next).toEqual([
          {
            _tag: "Say",
            text: "The agent may have started in session session:S as task. You may want to look there before retrying.",
          },
        ])
      }),
  )
})

describe("close", () => {
  it.effect("closes the block by id", () =>
    Effect.gen(function* () {
      const { result, calls } = yield* withRuntime({ blockClose: () => Effect.void }, (runtime) =>
        runtime.close("block:B"),
      )
      expect(calls).toEqual([{ method: "blockClose", args: ["block:B"] }])
      expect(result).toBeUndefined()
    }),
  )

  it.effect("a block that is gone reads gone", () =>
    Effect.gen(function* () {
      const { result } = yield* withRuntime({ blockClose: () => Effect.fail(rexError("not_found")) }, (runtime) =>
        runtime.close("block:B"),
      )
      expect(result).toEqual({ gone: true })
    }),
  )

  it.effect("fails when rex is unreachable", () =>
    Effect.gen(function* () {
      const { result } = yield* withRuntime({ blockClose: () => Effect.fail(rexError("unavailable")) }, (runtime) =>
        Effect.flip(runtime.close("block:B")),
      )
      expect(result.code).toBe("RUNTIME_UNAVAILABLE")
    }),
  )
})
