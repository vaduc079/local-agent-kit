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
const rootIdle = { state: "idle", at: 1 } as const
const rootWorking = { state: "working", at: 1 } as const
const S = 1_000_000_000_000
const R = S + 5_000

const decide = (derived: Derived, since: number | null, sawWorking = false, requestedAt = R) =>
  decideWake({ derived, since, requestedAt, sawWorking })
const quiet: WakeDecision = { wake: false }

describe("decideWake", () => {
  it("done/blocked/error wake when state_at > since; the cursor is max(T_req, state_at)", () => {
    for (const s of ["done", "blocked", "error"] as const)
      expect(decide(st(s, S + 10), S)).toEqual({ wake: true, reason: s, state: s, state_at: S + 10, since: R })
  })

  it("a record newer than T_req returns its own time as the cursor", () => {
    expect(decide(st("done", R + 7), S)).toMatchObject({ reason: "done", since: R + 7 })
  })

  it("state_at = since ± 1 µs: strict >", () => {
    expect(decide(st("done", S - 1), S)).toEqual(quiet)
    expect(decide(st("done", S), S)).toEqual(quiet)
    expect(decide(st("done", S + 1), S)).toMatchObject({ wake: true, reason: "done" })
  })

  it.each(["done", "blocked", "error"] as const)("null since wakes on %s", (s) => {
    expect(decide(st(s, 1), null)).toMatchObject({ wake: true, reason: s, since: R })
    expect(decide(st(s, null), null)).toMatchObject({ wake: true, reason: s, state_at: null, since: R })
  })

  it("carries blocked kind and exited exit_code", () => {
    expect(decide({ ...st("blocked", S + 1), kind: "auth" }, S)).toMatchObject({ kind: "auth" })
    expect(decide({ ...st("exited", null), exit_code: 3 }, S)).toMatchObject({ reason: "exited", exit_code: 3 })
  })

  it("exited and closed wake with no time: cursor T_req, whatever since is", () => {
    for (const s of ["exited", "closed"] as const)
      for (const since of [S, null, R + 100])
        expect(decide(st(s, null), since)).toEqual({ wake: true, reason: s, state: s, state_at: null, since: R })
  })

  it("startup idle (no working seen) is quiet", () => {
    expect(decide(st("idle", null, rootIdle), S, false)).toEqual(quiet)
    expect(decide(st("idle", 5, rootIdle), null, false)).toEqual(quiet)
  })

  it("aborted needs derived idle and root idle after working; the cursor is max(T_req, state_at)", () => {
    expect(decide(st("idle", null, rootIdle), S, true)).toEqual({
      wake: true,
      reason: "aborted",
      state: "idle",
      state_at: null,
      since: R,
    })
    expect(decide(st("idle", R + 3, rootIdle), S, true)).toMatchObject({
      reason: "aborted",
      state_at: R + 3,
      since: R + 3,
    })
  })

  it("idle with no root record never aborts, nor with a root that is not idle", () => {
    expect(decide(st("idle", null, null), S, true)).toEqual(quiet)
    expect(decide(st("idle", null, rootWorking), S, true)).toEqual(quiet)
  })

  it("working never wakes", () => {
    expect(decide(st("working", S + 10, rootWorking), S, true)).toEqual(quiet)
    expect(decide(st("working", S + 10, rootWorking), null, false)).toEqual(quiet)
  })
})

const rec = (state: string, updated_at: string, id?: string): RexRecord => ({
  ...(id === undefined ? {} : { id }),
  state,
  updated_at,
})

describe("decideWake over a derived snapshot", () => {
  const T1 = "2026-11-28T01:00:00.000001Z"
  const T2 = "2026-11-28T01:00:00.000002Z"
  it("a child blocked at or before since competing with a root idle is quiet, not aborted", () => {
    const derived = deriveState({
      records: [rec("idle", T1), rec("blocked", T2, "c1")],
      child: { pid: 1 },
      last_exit: null,
    })
    expect(derived.state).toBe("blocked")
    const since = derived.state_at
    expect(decideWake({ derived, since, requestedAt: R, sawWorking: true })).toEqual({ wake: false })
  })
})

const status = (id: string, state: string, us: number, extra: Record<string, unknown> = {}) =>
  ({ type: "status", id, record: { state, updated_at: formatTimestamp(us), ...extra } }) as const

describe("wakeOnEvent", () => {
  const P = 1_800_000_000_000_000
  const NOW = P + 9_000
  const ev = (event: Parameters<typeof wakeOnEvent>[0]["event"], since: number | null, sawWorking = false) =>
    wakeOnEvent({ event, since, sawWorking, now: NOW })

  it.each(["done", "blocked", "error"] as const)(
    "root %s wakes when since is null or updated_at > since; cursor updated_at",
    (s) => {
      expect(ev(status("", s, P), null)).toEqual({
        wake: true,
        reason: s,
        state: s,
        state_at: P,
        since: P,
        sawWorking: false,
      })
      expect(ev(status("", s, P), P - 1)).toMatchObject({ wake: true, reason: s, since: P })
      expect(ev(status("", s, P), P)).toEqual({ wake: false, sawWorking: false })
      expect(ev(status("", s, P), P + 1)).toEqual({ wake: false, sawWorking: false })
    },
  )

  it("a blocked event carries its kind; an unknown kind is dropped", () => {
    expect(ev(status("", "blocked", P, { kind: "question" }), null)).toMatchObject({ kind: "question" })
    expect(ev(status("c1", "blocked", P, { kind: "weird" }), null)).not.toHaveProperty("kind")
  })

  it.each(["blocked", "error"] as const)("child %s wakes under the same since rule; cursor updated_at", (s) => {
    expect(ev(status("c1", s, P), null)).toMatchObject({ wake: true, reason: s, state: s, state_at: P, since: P })
    expect(ev(status("c1", s, P), P - 1)).toMatchObject({ wake: true, reason: s })
    expect(ev(status("c1", s, P), P)).toMatchObject({ wake: false })
  })

  it("a child working, done, idle or unknown state is quiet and never sets sawWorking", () => {
    for (const s of ["working", "done", "idle", "sleeping"])
      expect(ev(status("c1", s, P), null, false)).toEqual({ wake: false, sawWorking: false })
  })

  it("root idle without sawWorking is quiet (startup idle)", () => {
    expect(ev(status("", "idle", P), null, false)).toEqual({ wake: false, sawWorking: false })
    expect(ev(status("", "sleeping", P), null, false)).toEqual({ wake: false, sawWorking: false })
  })

  it("root idle after sawWorking wakes aborted when since is null or updated_at > since; cursor updated_at", () => {
    expect(ev(status("", "idle", P), null, true)).toEqual({
      wake: true,
      reason: "aborted",
      state: "idle",
      state_at: P,
      since: P,
      sawWorking: true,
    })
    expect(ev(status("", "idle", P), P - 1, true)).toMatchObject({ wake: true, reason: "aborted" })
    expect(ev(status("", "idle", P), P, true)).toEqual({ wake: false, sawWorking: true })
    expect(ev(status("", "sleeping", P), null, true)).toMatchObject({ reason: "aborted" })
  })

  it("root working never wakes and sets sawWorking, whatever since is", () => {
    expect(ev(status("", "working", P), null, false)).toEqual({ wake: false, sawWorking: true })
    expect(ev(status("", "working", P - 5), P, false)).toEqual({ wake: false, sawWorking: true })
  })

  it("working then idle with null since wakes aborted", () => {
    const first = ev(status("", "working", P), null, false)
    expect(first.sawWorking).toBe(true)
    expect(ev(status("", "idle", P + 1), null, first.sawWorking)).toMatchObject({
      wake: true,
      reason: "aborted",
      since: P + 1,
    })
  })

  it("exited always wakes: no time, cursor is the clock, exit_code when a number", () => {
    for (const since of [null, P, NOW + 1])
      expect(ev({ type: "exited", exit_code: 2 }, since)).toEqual({
        wake: true,
        reason: "exited",
        state: "exited",
        state_at: null,
        exit_code: 2,
        since: NOW,
        sawWorking: false,
      })
    expect(ev({ type: "exited", exit_code: null }, null)).not.toHaveProperty("exit_code")
  })

  it("closed always wakes: no time, cursor is the clock", () => {
    for (const since of [null, P, NOW + 1])
      expect(ev({ type: "closed" }, since, true)).toEqual({
        wake: true,
        reason: "closed",
        state: "closed",
        state_at: null,
        since: NOW,
        sawWorking: true,
      })
  })

  it("an event older than any snapshot time but newer than since wakes with its updated_at as cursor", () => {
    expect(ev(status("", "done", P), P - 500)).toMatchObject({ wake: true, reason: "done", since: P })
  })

  it("an updated_at that does not parse is quiet", () => {
    expect(ev({ type: "status", id: "", record: { state: "done", updated_at: "garbage" } }, null)).toEqual({
      wake: false,
      sawWorking: false,
    })
  })

  it("compares instants across UTC offsets", () => {
    const event = {
      type: "status",
      id: "",
      record: { state: "done", updated_at: "2026-11-28T08:00:00.5+07:00" },
    } as const
    const half = Date.UTC(2026, 10, 28, 1, 0, 0, 500) * 1000
    expect(ev(event, half)).toEqual({ wake: false, sawWorking: false })
    expect(ev(event, half - 1)).toMatchObject({ wake: true, since: half })
  })
})
