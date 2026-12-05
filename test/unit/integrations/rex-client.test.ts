import { join } from "node:path"
import { afterEach, describe, expect, vi } from "vitest"
import { it } from "@effect/vitest"
import { NodeServices } from "@effect/platform-node"
import { Deferred, Effect, Fiber, Layer, Schedule, Stream } from "effect"
import { RexClient, type RexClientShape, rexClientLayer } from "../../../src/integrations/rex/RexClient.js"
import type { Observation } from "../../../src/shared/rex-wire.js"
import { type FakeResponse, installFakeRex } from "../../support/fake-rex.js"

const AUTOSTART = "--autostart=false"
const SRC = join(import.meta.dirname, "../../../src/integrations/rex")

const live = rexClientLayer.pipe(Layer.provide(NodeServices.layer))

const withRex = <A, E>(responses: ReadonlyArray<FakeResponse>, use: (rex: RexClientShape) => Effect.Effect<A, E>) =>
  Effect.gen(function* () {
    const fake = installFakeRex(responses)
    const rex = yield* RexClient
    const result = yield* use(rex)
    return { result, calls: fake.calls() }
  }).pipe(Effect.provide(live))

const luaCall = (argv: ReadonlyArray<string>) => ({
  head: argv.slice(0, -1),
  args: JSON.parse(argv.at(-1)!) as unknown,
})

const SNAPSHOT = {
  records: [{ state: "working", updated_at: "2026-11-29T01:00:00.000000Z" }],
  child: null,
  last_exit: null,
}

afterEach(() => vi.unstubAllEnvs())

describe("RexClient commands", () => {
  it.live("blockInspect asks for the block's session and window, scoped by the block id", () =>
    Effect.gen(function* () {
      const { result, calls } = yield* withRex(
        [{ stdout: '{"session_id":"session:S","block":{"window_id":"window:W"}}' }],
        (rex) => rex.blockInspect("block:B"),
      )
      expect(result).toEqual({ session_id: "session:S", window_id: "window:W" })
      expect(calls.map((c) => c.argv)).toEqual([
        [AUTOSTART, "block", "inspect", "-s", "block:B", "--json", "--", "block:B"],
      ])
    }),
  )

  it.live("windowNew starts the window unfocused and returns its first block", () =>
    Effect.gen(function* () {
      const { result, calls } = yield* withRex(
        [{ stdout: '{"window_id":"window:W","block_ids":["block:N","block:M"]}' }],
        (rex) => rex.windowNew({ session: "session:S", cwd: "/work", label: "task", argv: ["pi", "--model", "x"] }),
      )
      expect(result).toEqual({ window_id: "window:W", block_id: "block:N" })
      expect(calls.map((c) => c.argv)).toEqual([
        [
          AUTOSTART,
          "window",
          "new",
          "-s",
          "session:S",
          "--focus=false",
          "--keep-open",
          "--interactive",
          "--json",
          "-c",
          "/work",
          "task",
          "--",
          "pi",
          "--model",
          "x",
        ],
      ])
    }),
  )

  it.live("windowNew failure with exit 1 keeps both stdout and stderr", () =>
    Effect.gen(function* () {
      const { result } = yield* withRex([{ exit: 1, stdout: "partial\n", stderr: "boom\n" }], (rex) =>
        Effect.flip(rex.windowNew({ session: "session:S", cwd: "/work", label: "task", argv: ["pi"] })),
      )
      expect(result.message).toContain("boom")
      expect(result.message).toContain("partial\n")
    }),
  )

  it.live("windowNew killed by a signal keeps its stdout", () =>
    Effect.gen(function* () {
      const stdout = `${JSON.stringify({ window_id: "window:W", block_ids: ["block:B"] })}\n`
      const { result } = yield* withRex([{ stdout, signal: "SIGTERM" }], (rex) =>
        Effect.flip(rex.windowNew({ session: "session:S", cwd: "/work", label: "task", argv: ["pi"] })),
      )
      expect(result.kind).toBe("failed")
      expect(result.message).toContain(stdout)
    }),
  )

  it.live("windowNew keeps the raw stdout when it does not decode", () =>
    Effect.gen(function* () {
      const { result } = yield* withRex([{ stdout: "oops" }], (rex) =>
        Effect.flip(rex.windowNew({ session: "session:S", cwd: "/work", label: "task", argv: ["pi"] })),
      )
      expect(result.message).toContain("stdout: oops")
    }),
  )

  it.live("muteWindow mutes on the apps that show the session, and only those", () =>
    Effect.gen(function* () {
      const clients = {
        clients: [
          { client_id: "client:shows", info: { kind: "app" }, session_ids: ["session:S"] },
          { client_id: "client:other", info: { kind: "app" }, session_ids: ["session:T"] },
          { client_id: "client:cli", info: { kind: "cli" }, session_ids: ["session:S"] },
          { client_id: "client:none", info: { kind: "app" } },
        ],
      }
      const { calls } = yield* withRex([{ stdout: JSON.stringify(clients) }, {}], (rex) =>
        rex.muteWindow("session:S", "window:W"),
      )
      expect(calls.map((c) => c.argv)).toEqual([
        [AUTOSTART, "client", "ls", "--json"],
        [AUTOSTART, "-C", "client:shows", "do", "client.tab.mute", "muted=true", "window_id=window:W"],
      ])
    }),
  )

  it.live("muteWindow ignores a client that has no info", () =>
    Effect.gen(function* () {
      const clients = {
        clients: [
          { client_id: "client:peer", principal: { kind: "peer" }, connection_state: "connected" },
          { client_id: "client:shows", info: { kind: "app" }, session_ids: ["session:S"] },
        ],
      }
      const { calls } = yield* withRex([{ stdout: JSON.stringify(clients) }, {}], (rex) =>
        rex.muteWindow("session:S", "window:W"),
      )
      expect(calls.map((c) => c.argv.slice(1, 3))).toEqual([
        ["client", "ls"],
        ["-C", "client:shows"],
      ])
    }),
  )

  it.live("muteWindow fails, and mutes nothing, when client discovery fails", () =>
    Effect.gen(function* () {
      const { result, calls } = yield* withRex([{ exit: 1 }], (rex) =>
        Effect.flip(rex.muteWindow("session:S", "window:W")),
      )
      expect(result.kind).toBe("failed")
      expect(calls.map((c) => c.argv.slice(1, 3))).toEqual([["client", "ls"]])
    }),
  )

  it.live("muteWindow still tries the next app when one mute fails", () =>
    Effect.gen(function* () {
      const clients = {
        clients: [
          { client_id: "client:one", info: { kind: "app" }, session_ids: ["session:S"] },
          { client_id: "client:two", info: { kind: "app" }, session_ids: ["session:S"] },
        ],
      }
      const { calls } = yield* withRex([{ stdout: JSON.stringify(clients) }, { exit: 1 }, {}], (rex) =>
        rex.muteWindow("session:S", "window:W"),
      )
      expect(calls.map((c) => c.argv.slice(1, 3))).toEqual([
        ["client", "ls"],
        ["-C", "client:one"],
        ["-C", "client:two"],
      ])
    }),
  )

  it.live("sendText sends dash-leading text on stdin, never in argv", () =>
    Effect.gen(function* () {
      const { calls } = yield* withRex([{}], (rex) => rex.sendText("session:S", "block:B", "-n --flag"))
      expect(calls).toEqual([{ argv: [AUTOSTART, "send", "-s", "session:S", "-b", "block:B"], stdin: "-n --flag" }])
    }),
  )

  it.live("sendText wraps multi-line text in bracketed paste", () =>
    Effect.gen(function* () {
      const { calls } = yield* withRex([{}], (rex) => rex.sendText("session:S", "block:B", "one\ntwo"))
      expect(calls[0]?.stdin).toBe("\u001b[200~one\ntwo\u001b[201~")
    }),
  )

  it.live("submitText sends the text as is on stdin, with --submit, and lets rex paste it", () =>
    Effect.gen(function* () {
      const { calls } = yield* withRex([{}], (rex) => rex.submitText("session:S", "block:B", "-n one\ntwo"))
      expect(calls).toEqual([
        { argv: [AUTOSTART, "send", "--submit", "-s", "session:S", "-b", "block:B"], stdin: "-n one\ntwo" },
      ])
    }),
  )

  it.live("blockClose names its target", () =>
    Effect.gen(function* () {
      const { calls } = yield* withRex([{}], (rex) => rex.blockClose("block:B"))
      expect(calls.map((c) => c.argv)).toEqual([[AUTOSTART, "block", "close", "-s", "block:B", "--", "block:B"]])
    }),
  )

  it.live("blockClose and blockInspect pass a dash-leading id as an operand, after --", () =>
    Effect.gen(function* () {
      const { calls } = yield* withRex([{ exit: 3 }], (rex) =>
        Effect.andThen(Effect.flip(rex.blockClose("--help")), Effect.flip(rex.blockInspect("--help"))),
      )
      expect(calls.map((c) => c.argv)).toEqual([
        [AUTOSTART, "block", "close", "-s", "--help", "--", "--help"],
        [AUTOSTART, "block", "inspect", "-s", "--help", "--json", "--", "--help"],
      ])
    }),
  )
})

describe("RexClient exit codes", () => {
  it.live.each([
    { exit: 3, kind: "not_found" },
    { exit: 4, kind: "unavailable" },
    { exit: 1, kind: "failed" },
  ] as const)("exit $exit is $kind", ({ exit, kind }) =>
    Effect.gen(function* () {
      const { result } = yield* withRex([{ exit, stderr: "boom\n" }], (rex) => Effect.flip(rex.blockClose("block:B")))
      expect({ kind: result.kind, message: result.message }).toEqual({ kind, message: `rex exited ${exit}: boom` })
    }),
  )
})

const read = (stdout: string) =>
  withRex([{ stdout }], (rex) => rex.readState("session:S", "block:B")).pipe(Effect.map((r) => r.result))

describe("RexClient.readState", () => {
  it.live("runs read-state.lua for the one block", () =>
    Effect.gen(function* () {
      const { result, calls } = yield* withRex([{ stdout: '{"block:B":{"gone":true}}' }], (rex) =>
        rex.readState("session:S", "block:B"),
      )
      expect(result).toEqual({ gone: true })
      expect(calls).toHaveLength(1)
      expect(luaCall(calls[0]!.argv)).toEqual({
        head: [AUTOSTART, "do", "-s", "session:S", "-b", "block:B", join(SRC, "read-state.lua"), "--args"],
        args: { blocks: [{ session: "session:S", block: "block:B" }] },
      })
    }),
  )

  it.live("returns a live entry", () =>
    Effect.gen(function* () {
      expect(yield* read(JSON.stringify({ "block:B": SNAPSHOT }))).toEqual(SNAPSHOT)
    }),
  )

  it.live("fails on an error entry, naming its code", () =>
    Effect.gen(function* () {
      const e = yield* Effect.flip(read('{"block:B":{"error":{"code":"internal","message":"bad"}}}'))
      expect({ kind: e.kind, message: e.message }).toEqual({ kind: "failed", message: "read-state.lua: internal: bad" })
    }),
  )

  it.live("fails when the block's key is missing", () =>
    Effect.gen(function* () {
      const e = yield* Effect.flip(read('{"block:OTHER":{"gone":true}}'))
      expect({ kind: e.kind, message: e.message }).toEqual({
        kind: "failed",
        message: "read-state.lua returned no entry for block:B",
      })
    }),
  )

  it.live("fails with the raw stdout when it is not JSON", () =>
    Effect.gen(function* () {
      const e = yield* Effect.flip(read("not json"))
      expect(e.kind).toBe("failed")
      expect(e.message).toContain("stdout: not json")
    }),
  )
})

const alive = (pid: number): boolean => {
  try {
    process.kill(pid, 0)
    return true
  } catch {
    return false
  }
}

const until = (condition: () => boolean) =>
  Effect.suspend(() => (condition() ? Effect.void : Effect.fail("not yet"))).pipe(
    Effect.retry({ times: 100, schedule: Schedule.spaced("20 millis") }),
  )

describe("RexClient.watchBlock", () => {
  const watch = Effect.gen(function* () {
    const rex = yield* RexClient
    return yield* Stream.runCollect(rex.watchBlock("session:S", "block:B"))
  })

  it.live("runs wait-agent.lua and emits its lines until rex exits 0", () =>
    Effect.gen(function* () {
      const fake = installFakeRex([
        {
          stdout: `${JSON.stringify({ type: "snapshot", ...SNAPSHOT })}\n{"type":"exited","exit_code":5}\n{"type":"closed"}\n`,
        },
      ])
      const lines = yield* watch
      expect(lines).toEqual([{ type: "snapshot", ...SNAPSHOT }, { type: "exited", exit_code: 5 }, { type: "closed" }])
      expect(fake.calls()).toHaveLength(1)
      expect(luaCall(fake.calls()[0]!.argv)).toEqual({
        head: [
          AUTOSTART,
          "do",
          "--fail-fast",
          "-s",
          "session:S",
          "-b",
          "block:B",
          join(SRC, "wait-agent.lua"),
          "--args",
        ],
        args: { session: "session:S", block: "block:B" },
      })
    }).pipe(Effect.provide(live)),
  )

  it.live("fails not_found when rex exits 3", () =>
    Effect.gen(function* () {
      installFakeRex([{ exit: 3 }])
      expect((yield* Effect.flip(watch)).kind).toBe("not_found")
    }).pipe(Effect.provide(live)),
  )

  it.live("fails on a line that is not an observation", () =>
    Effect.gen(function* () {
      installFakeRex([{ stdout: '{"type":"nope"}\n' }])
      expect((yield* Effect.flip(watch)).kind).toBe("failed")
    }).pipe(Effect.provide(live)),
  )

  it.live("delivers the snapshot while rex is alive, and kills rex when interrupted", () =>
    Effect.gen(function* () {
      const fake = installFakeRex([
        {
          stdout: `${JSON.stringify({ type: "snapshot", ...SNAPSHOT })}\n`,
          stderr: "listening: unix:///x\n",
          hang: true,
        },
      ])
      const rex = yield* RexClient
      const seen = yield* Deferred.make<Observation>()
      const fiber = yield* Effect.forkChild(
        Stream.runForEach(rex.watchBlock("session:S", "block:B"), (o) => Deferred.succeed(seen, o)),
      )
      expect(yield* Deferred.await(seen)).toEqual({ type: "snapshot", ...SNAPSHOT })
      const pid = fake.pid()
      expect(alive(pid)).toBe(true)
      yield* Fiber.interrupt(fiber)
      yield* until(() => !alive(pid))
    }).pipe(Effect.provide(live)),
  )

  it.live("yields the snapshot, then fails unavailable when the server goes away (exit 4)", () =>
    Effect.gen(function* () {
      installFakeRex([
        { stdout: `${JSON.stringify({ type: "snapshot", ...SNAPSHOT })}\n`, stderr: "listening: unix:///x\n", exit: 4 },
      ])
      const rex = yield* RexClient
      const seen: Array<Observation> = []
      const e = yield* Effect.flip(
        Stream.runForEach(rex.watchBlock("session:S", "block:B"), (o) => Effect.sync(() => void seen.push(o))),
      )
      expect(seen).toEqual([{ type: "snapshot", ...SNAPSHOT }])
      expect(e.kind).toBe("unavailable")
    }).pipe(Effect.provide(live)),
  )
})
