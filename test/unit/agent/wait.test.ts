import { describe, expect } from "vitest"
import { it } from "@effect/vitest"
import { Cause, Duration, Effect, Exit, Result } from "effect"
import { TestClock } from "effect/testing"
import { agentError } from "../../../src/agent/domain/errors.js"
import type { Observation, RuntimeInfo, WaitInput } from "../../../src/agent/domain/model.js"
import { wait, type WaitDone } from "../../../src/agent/wait.js"
import { formatTimestamp } from "../../../src/shared/time.js"
import { makeFakeRuntime, type RuntimeScript, type WatchScript } from "../../support/fake-runtime.js"

const AT: RuntimeInfo = { name: "rex", session: "session:S", window: "window:W", block: "block:B" }
const ID = "block:B"

/** Report times, all before the clock's start so a cursor taken from the clock would skip them. */
const T = (n: number) => `2026-11-29T10:00:0${n}.000000Z`
const NOW = Date.parse("2026-11-29T10:00:30.000Z")
const iso = (ms: number) => formatTimestamp(ms * 1000)

const rec = (state: string, updated_at: string, extra: { id?: string; kind?: string } = {}) => ({
  state,
  updated_at,
  ...extra,
})
const snapshot = (...records: ReadonlyArray<ReturnType<typeof rec>>): Observation => ({
  type: "snapshot",
  records,
  child: {},
  last_exit: null,
})
const status = (id: string, state: string, updated_at: string, kind?: string): Observation => ({
  type: "status",
  id,
  record: rec(state, updated_at, kind === undefined ? {} : { kind }),
})

const unavailable = agentError({ code: "RUNTIME_UNAVAILABLE" }, "rex is not reachable")
const failed = agentError({ code: "RUNTIME_ERROR" }, "rex failed")
const open = (...events: WatchScript["events"]): WatchScript => ({ events, ending: "open" })

interface RunOptions {
  readonly script: Pick<RuntimeScript, "locate" | "watch">
  readonly input?: Partial<WaitInput>
  /** Moves the wall clock back right after the wait starts; the monotonic clock does not move back. */
  readonly rewind?: Duration.Input
  readonly before?: Duration.Input
  readonly advance?: Duration.Input
}

/** Every watch's scope must be closed once `wait` returns. */
const run = ({ script, input, rewind, before, advance = "1 second" }: RunOptions) =>
  Effect.gen(function* () {
    yield* TestClock.setTime(NOW)
    const fake = makeFakeRuntime({ locate: [AT], ...script })
    const fiber = yield* wait({ id: ID, timeout: Duration.hours(2), ...input }).pipe(
      Effect.provide(fake.layer),
      Effect.forkChild,
    )
    if (rewind !== undefined) yield* TestClock.setTime(NOW - Duration.toMillis(rewind))
    if (before !== undefined) {
      yield* TestClock.adjust(before)
      if (fiber.pollUnsafe() !== undefined) return expect.unreachable("wait ended too early")
    }
    yield* TestClock.adjust(advance)
    const exit = fiber.pollUnsafe()
    if (exit === undefined) return expect.unreachable("wait was still running")
    expect(fake.watches.map((w) => w.closed)).toEqual(fake.watches.map(() => true))
    return { exit, watches: fake.watches }
  })

const woke = (exit: Exit.Exit<WaitDone, unknown>) => {
  if (!Exit.isSuccess(exit) || exit.value.status !== "woke") return expect.unreachable(`not a wake: ${String(exit)}`)
  return exit.value
}
const timedOut = (exit: Exit.Exit<WaitDone, unknown>) => {
  if (!Exit.isSuccess(exit) || exit.value.status !== "timed_out") {
    return expect.unreachable(`not a timeout: ${String(exit)}`)
  }
  return exit.value
}
const failure = (exit: Exit.Exit<WaitDone, { code: string; message: string }>) => {
  if (!Exit.isFailure(exit)) return expect.unreachable("wait succeeded")
  const error = Cause.findError(exit.cause)
  if (Result.isFailure(error)) return expect.unreachable("wait failed without a typed error")
  return error.success
}

describe("wake", () => {
  it.effect("wakes from the snapshot, with the clock as cursor", () =>
    Effect.gen(function* () {
      const { exit } = yield* run({
        script: { watch: [open(snapshot(rec("done", T(3))))] },
      })
      expect(woke(exit)).toMatchObject({
        reason: "done",
        state: "done",
        state_at: T(3),
        since: iso(NOW),
      })
    }),
  )

  it.effect("wakes on a child blocked report in a working → blocked → working burst", () =>
    Effect.gen(function* () {
      const { exit } = yield* run({
        script: {
          watch: [
            open(
              snapshot(rec("idle", T(0))),
              status("", "working", T(1)),
              status("c1", "blocked", T(2), "permission"),
              status("", "working", T(3)),
            ),
          ],
        },
      })
      expect(woke(exit)).toMatchObject({ reason: "blocked", kind: "permission", state_at: T(2), since: T(2) })
    }),
  )

  it.effect("wakes on an exited event, with the clock as cursor and no state_at", () =>
    Effect.gen(function* () {
      const { exit } = yield* run({
        script: { watch: [open(snapshot(rec("working", T(1))), { type: "exited", exit_code: 7 })] },
      })
      expect(woke(exit)).toMatchObject({
        reason: "exited",
        state: "exited",
        state_at: null,
        exit_code: 7,
        since: iso(NOW),
      })
    }),
  )

  it.effect("keeps the first wait's cursor from skipping a report stamped before the first line was read", () =>
    Effect.gen(function* () {
      const watch = open(snapshot(rec("working", T(0))), status("", "done", T(1)))
      const first = yield* run({ script: { watch: [watch] } })
      const cursor = woke(first.exit).since
      expect(cursor).toBe(T(1))

      const second = yield* run({
        script: { watch: [open(snapshot(rec("done", T(2))))] },
        input: { since: cursor },
      })
      expect(woke(second.exit)).toMatchObject({ reason: "done", state_at: T(2) })
    }),
  )

  it.effect("wakes on an event older than the snapshot when it is newer than since", () =>
    Effect.gen(function* () {
      const { exit } = yield* run({
        script: { watch: [open(snapshot(rec("working", T(3))), status("", "done", T(2)))] },
        input: { since: T(1) },
      })
      expect(woke(exit)).toMatchObject({ reason: "done", state_at: T(2), since: T(2) })
    }),
  )
})

describe("workingAt", () => {
  it.effect(
    "keeps since and workingAt across a restart: an old done stays quiet, a newer root idle wakes aborted",
    () =>
      Effect.gen(function* () {
        const { exit } = yield* run({
          script: {
            watch: [
              { events: [snapshot(rec("working", T(1)))], ending: failed },
              open(snapshot(rec("done", T(1))), status("", "done", T(1)), status("", "idle", T(2))),
            ],
          },
          input: { since: T(1) },
          advance: "2 seconds",
        })
        expect(woke(exit)).toMatchObject({ reason: "aborted", state: "idle", state_at: T(2), since: T(2) })
      }),
  )

  it.effect("keeps the newest workingAt when a restart reads an older root working snapshot", () =>
    Effect.gen(function* () {
      const { exit } = yield* run({
        script: {
          watch: [
            { events: [snapshot(rec("working", T(3)))], ending: failed },
            open(snapshot(rec("working", T(1))), status("", "idle", T(2)), status("", "idle", T(4))),
          ],
        },
        advance: "2 seconds",
      })
      expect(woke(exit)).toMatchObject({ reason: "aborted", state: "idle", state_at: T(4), since: T(4) })
    }),
  )

  it.effect("raises workingAt from a root working snapshot that a newer child blocked masks", () =>
    Effect.gen(function* () {
      const { exit } = yield* run({
        script: {
          watch: [
            open(
              snapshot(rec("working", T(2)), rec("blocked", T(3), { id: "c1", kind: "permission" })),
              status("", "idle", T(4)),
            ),
          ],
        },
        input: { since: T(3) },
      })
      expect(woke(exit)).toMatchObject({ reason: "aborted", state_at: T(4) })
    }),
  )

  it.effect("keeps a held-back root idle older than the working snapshot quiet", () =>
    Effect.gen(function* () {
      const { exit } = yield* run({
        script: {
          watch: [open(snapshot(rec("working", T(2))), status("", "idle", T(1)), status("", "done", T(3)))],
        },
        input: { since: T(0) },
      })
      expect(woke(exit)).toMatchObject({ reason: "done", state_at: T(3) })
    }),
  )
})

describe("outage budget", () => {
  it.effect.each([
    { name: "exit 4", error: unavailable, code: "RUNTIME_UNAVAILABLE" },
    { name: "any other exit", error: failed, code: "RUNTIME_ERROR" },
  ])("snapshot then $name on every attempt fails $code within 30 s", ({ error, code }) =>
    Effect.gen(function* () {
      const { exit, watches } = yield* run({
        script: { watch: [{ events: [snapshot(rec("working", T(1)))], ending: error }] },
        before: "29 seconds",
        advance: "1 second",
      })
      expect(failure(exit).code).toBe(code)
      expect(watches.length).toBeGreaterThan(1)
    }),
  )

  it.effect("a watch that stays up 30 s resets the budget", () =>
    Effect.gen(function* () {
      const { exit } = yield* run({
        script: {
          watch: [
            { events: [], ending: failed },
            { events: [snapshot(rec("working", T(1))), { delay: "30 seconds" }], ending: failed },
            open(snapshot(rec("done", T(2)))),
          ],
        },
        advance: "33 seconds",
      })
      expect(woke(exit)).toMatchObject({ reason: "done" })
    }),
  )

  it.effect("a restarted watch up only 29 s before failing does not reset the budget", () =>
    Effect.gen(function* () {
      const { exit, watches } = yield* run({
        script: {
          watch: [
            { events: [], ending: failed },
            { events: [snapshot(rec("working", T(1))), { delay: "29 seconds" }], ending: failed },
            open(snapshot(rec("done", T(2)))),
          ],
        },
        before: "29 seconds",
        advance: "1 second",
      })
      expect(failure(exit).code).toBe("RUNTIME_ERROR")
      expect(watches).toHaveLength(2)
    }),
  )

  it.effect("a healthy restart that stays quiet past the original budget does not fail, and wakes later", () =>
    Effect.gen(function* () {
      const { exit } = yield* run({
        script: {
          watch: [
            { events: [], ending: failed },
            open(snapshot(rec("working", T(1))), { delay: "40 seconds" }, status("", "done", T(2))),
          ],
        },
        advance: "41 seconds",
      })
      expect(woke(exit)).toMatchObject({ reason: "done", state_at: T(2) })
    }),
  )

  it.effect.each([
    { name: "an error line", first: { events: [{ type: "error", code: "x", message: "boom" }], ending: "open" } },
    { name: "a failed observation stream", first: { events: [], ending: failed } },
  ] as const)("$name counts as a failure and the watch restarts", ({ first }) =>
    Effect.gen(function* () {
      const { exit, watches } = yield* run({
        script: { watch: [first, open(snapshot(rec("done", T(1))))] },
        advance: "2 seconds",
      })
      expect(woke(exit)).toMatchObject({ reason: "done" })
      expect(watches).toHaveLength(2)
    }),
  )

  it.effect("an error line on every attempt fails RUNTIME_ERROR with its message", () =>
    Effect.gen(function* () {
      const { exit } = yield* run({
        script: { watch: [open({ type: "error", code: "x", message: "boom" })] },
        advance: "30 seconds",
      })
      expect(failure(exit)).toMatchObject({ code: "RUNTIME_ERROR", message: "boom" })
    }),
  )

  it.effect("a watch that ends quietly without a wake is an outage", () =>
    Effect.gen(function* () {
      const { exit } = yield* run({
        script: { watch: [{ events: [snapshot(rec("working", T(1)))], ending: "exit" }] },
        advance: "30 seconds",
      })
      expect(failure(exit).code).toBe("RUNTIME_ERROR")
    }),
  )

  it.effect("a failing locate at a restart is an outage that recovers", () =>
    Effect.gen(function* () {
      const { exit } = yield* run({
        script: {
          locate: [AT, unavailable, AT],
          watch: [{ events: [snapshot(rec("working", T(1)))], ending: failed }, open(snapshot(rec("done", T(2))))],
        },
        advance: "3 seconds",
      })
      expect(woke(exit)).toMatchObject({ reason: "done" })
    }),
  )
})

describe("deadline", () => {
  it.effect("a silent open stream ends at the deadline, with no snapshot", () =>
    Effect.gen(function* () {
      const { exit, watches } = yield* run({
        script: { watch: [open()] },
        input: { timeout: Duration.seconds(10) },
        before: "9 seconds",
        advance: "1 second",
      })
      expect(watches).toHaveLength(1)
      expect(timedOut(exit)).toMatchObject({ reason: null, state: null, state_at: null, since: null })
    }),
  )

  it.effect("the timeout reports the latest snapshot and echoes since in canonical form", () =>
    Effect.gen(function* () {
      const { exit } = yield* run({
        script: {
          watch: [{ events: [snapshot(rec("working", T(1)))], ending: failed }, open(snapshot(rec("working", T(2))))],
        },
        input: { timeout: Duration.seconds(10), since: "2026-11-29T18:00:00.5+08:00" },
        advance: "10 seconds",
      })
      const done = timedOut(exit)
      expect(done).toMatchObject({ state: "working", state_at: T(2), since: "2026-11-29T10:00:00.500000Z" })
      expect(done.next).toMatchObject([{ verb: "wait", id: ID, since: "2026-11-29T10:00:00.500000Z" }])
    }),
  )

  it.effect("elapsed time is monotonic: a wall clock stepped back does not extend the outage budget", () =>
    Effect.gen(function* () {
      const { exit } = yield* run({
        script: { watch: [{ events: [], ending: unavailable }] },
        rewind: "10 seconds",
        before: "29 seconds",
        advance: "1 second",
      })
      expect(failure(exit).code).toBe("RUNTIME_UNAVAILABLE")
    }),
  )

  // The budget ends at 20 s of wall time, before the deadline timer is due at 30 s, but at the deadline in elapsed time.
  it.effect("a budget that ends at the deadline gives timed_out", () =>
    Effect.gen(function* () {
      const { exit } = yield* run({
        script: { watch: [{ events: [], ending: unavailable }] },
        input: { timeout: Duration.seconds(30) },
        rewind: "10 seconds",
        before: "29 seconds",
        advance: "1 second",
      })
      timedOut(exit)
    }),
  )
})

describe("closed", () => {
  it.effect("locate finding the block gone at a restart wakes closed, with the clock as cursor", () =>
    Effect.gen(function* () {
      const { exit } = yield* run({
        script: {
          locate: [AT, { gone: true }],
          watch: [{ events: [snapshot(rec("working", T(1)))], ending: failed }],
        },
      })
      expect(woke(exit)).toMatchObject({ reason: "closed", state: "closed", state_at: null, since: iso(NOW + 1000) })
    }),
  )

  it.effect("rex do exit 3 at watch start wakes closed with no state_at", () =>
    Effect.gen(function* () {
      const { exit } = yield* run({
        script: { watch: [{ events: [], ending: agentError({ code: "NOT_FOUND" }, "no such block") }] },
      })
      expect(woke(exit)).toMatchObject({ reason: "closed", state_at: null, since: iso(NOW) })
    }),
  )
})

describe("input", () => {
  it.effect("an unparsable since is INVALID_ARGUMENT before any runtime call", () =>
    Effect.gen(function* () {
      const exit = yield* Effect.exit(
        wait({ id: ID, since: "yesterday", timeout: Duration.seconds(1) }).pipe(
          Effect.provide(makeFakeRuntime({}).layer),
        ),
      )
      expect(failure(exit).code).toBe("INVALID_ARGUMENT")
    }),
  )
})
