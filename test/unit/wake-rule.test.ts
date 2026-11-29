import { describe, expect, it } from "@effect/vitest"
import { deriveState, type Derived } from "../../src/agent/domain/derive-state.js"
import type { RexRecord, State } from "../../src/agent/domain/model.js"
import { decideWake, wakeOnEvent, type WakeDecision } from "../../src/agent/domain/wake-rule.js"
import { formatTimestamp } from "../../src/shared/time.js"

const st = (state: State, state_at: number | null, root: Derived["root"] = null): Derived => ({
  state,
  state_at,
  root,
})
const inputSince = 1_000_000_000_000
const requestedAt = inputSince + 5_000
const workingAt = inputSince - 2_000
const rootIdle = { state: "idle", at: workingAt + 1 } as const
const rootWorking = { state: "working", at: workingAt } as const

const decide = (derived: Derived, since: number | null, seen: number | null = null) =>
  decideWake({ derived, since, requestedAt, workingAt: seen })
const quiet: WakeDecision = { wake: false }

describe("decideWake", () => {
  it("done/blocked/error wake when state_at > since; the cursor is max(T_req, state_at)", () => {
    for (const s of ["done", "blocked", "error"] as const)
      expect(decide(st(s, inputSince + 10), inputSince)).toEqual({
        wake: true,
        reason: s,
        state: s,
        state_at: inputSince + 10,
        since: requestedAt,
      })
  })

  it("a record newer than T_req returns its own time as the cursor", () => {
    expect(decide(st("done", requestedAt + 7), inputSince)).toMatchObject({ reason: "done", since: requestedAt + 7 })
  })

  it("state_at = since ± 1 µs: strict >", () => {
    expect(decide(st("done", inputSince - 1), inputSince)).toEqual(quiet)
    expect(decide(st("done", inputSince), inputSince)).toEqual(quiet)
    expect(decide(st("done", inputSince + 1), inputSince)).toMatchObject({ wake: true, reason: "done" })
  })

  it.each(["done", "blocked", "error"] as const)("null since wakes on %s", (s) => {
    expect(decide(st(s, 1), null)).toMatchObject({ wake: true, reason: s, since: requestedAt })
    expect(decide(st(s, null), null)).toMatchObject({ wake: true, reason: s, state_at: null, since: requestedAt })
  })

  it("carries blocked kind and exited exit_code", () => {
    expect(decide({ ...st("blocked", inputSince + 1), kind: "auth" }, inputSince)).toMatchObject({ kind: "auth" })
    expect(decide({ ...st("exited", null), exit_code: 3 }, inputSince)).toMatchObject({
      reason: "exited",
      exit_code: 3,
    })
  })

  it("exited and closed wake with no time: cursor T_req, whatever since is", () => {
    for (const s of ["exited", "closed"] as const)
      for (const since of [inputSince, null, requestedAt + 100])
        expect(decide(st(s, null), since)).toEqual({
          wake: true,
          reason: s,
          state: s,
          state_at: null,
          since: requestedAt,
        })
  })

  it("startup idle (no working seen) is quiet", () => {
    expect(decide(st("idle", null, rootIdle), inputSince, null)).toEqual(quiet)
    expect(decide(st("idle", 5, rootIdle), null, null)).toEqual(quiet)
  })

  it("aborted needs derived idle and root idle after working; the cursor is max(T_req, state_at)", () => {
    expect(decide(st("idle", null, rootIdle), inputSince, workingAt)).toEqual({
      wake: true,
      reason: "aborted",
      state: "idle",
      state_at: null,
      since: requestedAt,
    })
    expect(decide(st("idle", requestedAt + 3, rootIdle), inputSince, workingAt)).toMatchObject({
      reason: "aborted",
      state_at: requestedAt + 3,
      since: requestedAt + 3,
    })
  })

  it("a root idle at or before workingAt is quiet; one µs after wakes aborted", () => {
    expect(decide(st("idle", null, { state: "idle", at: workingAt - 1 }), inputSince, workingAt)).toEqual(quiet)
    expect(decide(st("idle", null, { state: "idle", at: workingAt }), inputSince, workingAt)).toEqual(quiet)
    expect(decide(st("idle", null, { state: "idle", at: workingAt + 1 }), inputSince, workingAt)).toMatchObject({
      reason: "aborted",
    })
  })

  it("idle with no root record never aborts, nor with a root that is not idle", () => {
    expect(decide(st("idle", null, null), inputSince, workingAt)).toEqual(quiet)
    expect(decide(st("idle", null, rootWorking), inputSince, workingAt)).toEqual(quiet)
  })

  it("working never wakes", () => {
    expect(decide(st("working", inputSince + 10, rootWorking), inputSince, workingAt)).toEqual(quiet)
    expect(decide(st("working", inputSince + 10, rootWorking), null, null)).toEqual(quiet)
  })
})

const rec = (state: string, updated_at: string, id?: string): RexRecord => ({
  ...(id === undefined ? {} : { id }),
  state,
  updated_at,
})

const snapshot = (idleAt: number) =>
  deriveState({ records: [rec("idle", formatTimestamp(idleAt))], child: { pid: 1 }, last_exit: null })

describe("decideWake over a derived snapshot", () => {
  const childAt = 1_800_000_000_000_000
  it("a child blocked at or before since competing with a root idle is quiet, not aborted", () => {
    const derived = deriveState({
      records: [rec("idle", formatTimestamp(childAt - 1)), rec("blocked", formatTimestamp(childAt), "c1")],
      child: { pid: 1 },
      last_exit: null,
    })
    expect(derived.state).toBe("blocked")
    expect(decideWake({ derived, since: childAt, requestedAt, workingAt })).toEqual({ wake: false })
  })

  it("a snapshot root idle at or before workingAt is quiet; after it wakes aborted", () => {
    expect(decideWake({ derived: snapshot(childAt), since: null, requestedAt, workingAt: childAt })).toEqual({
      wake: false,
    })
    expect(decideWake({ derived: snapshot(childAt + 1), since: null, requestedAt, workingAt: childAt })).toMatchObject({
      wake: true,
      reason: "aborted",
    })
  })
})

const status = (id: string, state: string, us: number, extra: Record<string, unknown> = {}) =>
  ({ type: "status", id, record: { state, updated_at: formatTimestamp(us), ...extra } }) as const

describe("wakeOnEvent", () => {
  const eventAt = 1_800_000_000_000_000
  const NOW = eventAt + 9_000
  const ev = (event: Parameters<typeof wakeOnEvent>[0]["event"], since: number | null, seen: number | null = null) =>
    wakeOnEvent({ event, since, workingAt: seen, now: NOW })

  it.each(["done", "blocked", "error"] as const)(
    "root %s wakes when since is null or updated_at > since; cursor updated_at",
    (s) => {
      expect(ev(status("", s, eventAt), null)).toEqual({
        wake: true,
        reason: s,
        state: s,
        state_at: eventAt,
        since: eventAt,
        workingAt: null,
      })
      expect(ev(status("", s, eventAt), eventAt - 1)).toMatchObject({ wake: true, reason: s, since: eventAt })
      expect(ev(status("", s, eventAt), eventAt)).toEqual({ wake: false, workingAt: null })
      expect(ev(status("", s, eventAt), eventAt + 1)).toEqual({ wake: false, workingAt: null })
    },
  )

  it("a blocked event carries its kind; an unknown kind is dropped", () => {
    expect(ev(status("", "blocked", eventAt, { kind: "question" }), null)).toMatchObject({ kind: "question" })
    expect(ev(status("c1", "blocked", eventAt, { kind: "weird" }), null)).not.toHaveProperty("kind")
  })

  it.each(["blocked", "error"] as const)("child %s wakes under the same since rule; cursor updated_at", (s) => {
    expect(ev(status("c1", s, eventAt), null)).toMatchObject({
      wake: true,
      reason: s,
      state: s,
      state_at: eventAt,
      since: eventAt,
    })
    expect(ev(status("c1", s, eventAt), eventAt - 1)).toMatchObject({ wake: true, reason: s })
    expect(ev(status("c1", s, eventAt), eventAt)).toMatchObject({ wake: false })
  })

  const workedAt = eventAt - 1_000

  it("a child working, done, idle or unknown state is quiet and leaves workingAt unchanged", () => {
    for (const s of ["working", "done", "idle", "sleeping"])
      expect(ev(status("c1", s, eventAt), null, null)).toEqual({ wake: false, workingAt: null })
    expect(ev(status("c1", "idle", eventAt), eventAt - 1, workedAt)).toEqual({ wake: false, workingAt: workedAt })
    expect(ev(status("c1", "working", eventAt), null, workedAt)).toEqual({ wake: false, workingAt: workedAt })
  })

  it("root idle without workingAt is quiet (startup idle)", () => {
    expect(ev(status("", "idle", eventAt), null, null)).toEqual({ wake: false, workingAt: null })
    expect(ev(status("", "sleeping", eventAt), null, null)).toEqual({ wake: false, workingAt: null })
  })

  it("root idle newer than workingAt wakes aborted when since is null or updated_at > since; cursor updated_at", () => {
    expect(ev(status("", "idle", eventAt), null, workedAt)).toEqual({
      wake: true,
      reason: "aborted",
      state: "idle",
      state_at: eventAt,
      since: eventAt,
      workingAt: workedAt,
    })
    expect(ev(status("", "idle", eventAt), eventAt - 1, workedAt)).toMatchObject({ wake: true, reason: "aborted" })
    expect(ev(status("", "idle", eventAt), eventAt, workedAt)).toEqual({ wake: false, workingAt: workedAt })
    expect(ev(status("", "sleeping", eventAt), null, workedAt)).toMatchObject({ reason: "aborted" })
  })

  it("a held-back root idle at or before workingAt but newer than since is quiet; one µs after wakes", () => {
    expect(ev(status("", "idle", workedAt - 1), workedAt - 500, workedAt)).toEqual({ wake: false, workingAt: workedAt })
    expect(ev(status("", "idle", workedAt), workedAt - 500, workedAt)).toEqual({ wake: false, workingAt: workedAt })
    expect(ev(status("", "idle", workedAt + 1), workedAt - 500, workedAt)).toMatchObject({
      wake: true,
      reason: "aborted",
    })
  })

  it("root working never wakes and sets workingAt to its updated_at, whatever since is", () => {
    expect(ev(status("", "working", eventAt), null, null)).toEqual({ wake: false, workingAt: eventAt })
    expect(ev(status("", "working", eventAt - 5), eventAt, null)).toEqual({ wake: false, workingAt: eventAt - 5 })
  })

  it("a root working older than workingAt leaves it unchanged; a newer one raises it", () => {
    expect(ev(status("", "working", workedAt - 1), null, workedAt)).toEqual({ wake: false, workingAt: workedAt })
    expect(ev(status("", "working", workedAt + 1), null, workedAt)).toEqual({ wake: false, workingAt: workedAt + 1 })
  })

  it("working then idle with null since wakes aborted", () => {
    const first = ev(status("", "working", eventAt), null, null)
    expect(ev(status("", "idle", eventAt + 1), null, first.workingAt)).toMatchObject({
      wake: true,
      reason: "aborted",
      since: eventAt + 1,
    })
  })

  it("exited always wakes: no time, cursor is the clock, exit_code when a number", () => {
    for (const since of [null, eventAt, NOW + 1])
      expect(ev({ type: "exited", exit_code: 2 }, since)).toEqual({
        wake: true,
        reason: "exited",
        state: "exited",
        state_at: null,
        exit_code: 2,
        since: NOW,
        workingAt: null,
      })
    expect(ev({ type: "exited", exit_code: null }, null)).not.toHaveProperty("exit_code")
  })

  it("closed always wakes: no time, cursor is the clock", () => {
    for (const since of [null, eventAt, NOW + 1])
      expect(ev({ type: "closed" }, since, workedAt)).toEqual({
        wake: true,
        reason: "closed",
        state: "closed",
        state_at: null,
        since: NOW,
        workingAt: workedAt,
      })
  })

  it("an event older than any snapshot time but newer than since wakes with its updated_at as cursor", () => {
    expect(ev(status("", "done", eventAt), eventAt - 500)).toMatchObject({ wake: true, reason: "done", since: eventAt })
  })

  it("an updated_at that does not parse is quiet and leaves workingAt unchanged", () => {
    for (const state of ["done", "working", "idle"])
      expect(ev({ type: "status", id: "", record: { state, updated_at: "garbage" } }, null, workedAt)).toEqual({
        wake: false,
        workingAt: workedAt,
      })
  })

  it("compares instants across UTC offsets", () => {
    const event = {
      type: "status",
      id: "",
      record: { state: "done", updated_at: "2026-11-28T08:00:00.5+07:00" },
    } as const
    const half = Date.UTC(2026, 10, 28, 1, 0, 0, 500) * 1000
    expect(ev(event, half)).toEqual({ wake: false, workingAt: null })
    expect(ev(event, half - 1)).toMatchObject({ wake: true, since: half })
  })
})
