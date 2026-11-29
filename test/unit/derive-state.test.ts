import { describe, expect, it } from "@effect/vitest"
import { Result } from "effect"
import { deriveState, type Derived } from "../../src/agent/domain/derive-state.js"
import type { RexRecord, RexSnapshot } from "../../src/agent/domain/model.js"
import { parseTimestamp } from "../../src/shared/time.js"

const us = (s: string): number => {
  const r = parseTimestamp(s)
  if (Result.isFailure(r)) throw new Error(`bad timestamp ${s}`)
  return r.success
}

const rec = (state: string, updated_at: string, extra: Record<string, unknown> = {}): RexRecord =>
  ({ state, updated_at, ...extra }) as RexRecord
const snap = (records: ReadonlyArray<RexRecord>, over: Partial<RexSnapshot> = {}): Derived =>
  deriveState({ records, child: { pid: 1 }, last_exit: null, ...over })

const T1 = "2026-11-28T01:00:00.000001Z"
const T2 = "2026-11-28T01:00:00.000002Z"

describe("deriveState rows", () => {
  it("row 1: gone -> closed, no time", () => {
    expect(deriveState({ gone: true })).toEqual({ state: "closed", state_at: null, root: null })
  })

  it("row 2: no child and last_exit -> exited with exit_code", () => {
    expect(snap([rec("working", T1)], { child: null, last_exit: { exit_code: 3 } })).toEqual({
      state: "exited",
      state_at: null,
      exit_code: 3,
      root: null,
    })
  })

  it("row 2: last_exit without a code or with a null code -> exited, no exit_code; a live child is not exited", () => {
    for (const last_exit of [{}, { exit_code: null }])
      expect(snap([], { child: null, last_exit })).toEqual({ state: "exited", state_at: null, root: null })
    expect(snap([], { child: { pid: 1 }, last_exit: { exit_code: 1 } }).state).toBe("idle")
  })

  it("row 3: root record gives its state and time; a root id of absent or empty is the same", () => {
    expect(snap([rec("working", T1, { id: "" })])).toEqual({
      state: "working",
      state_at: us(T1),
      root: { state: "working", at: us(T1) },
    })
    expect(snap([rec("done", T1)])).toMatchObject({ state: "done", state_at: us(T1) })
    expect(snap([rec("done", T1, { id: "x" })]).state).toBe("idle")
  })

  it("row 3: blocked carries kind; unknown or null kind is dropped; kind is not set for other states", () => {
    expect(snap([rec("blocked", T1, { kind: "permission" })])).toEqual({
      state: "blocked",
      state_at: us(T1),
      kind: "permission",
      root: { state: "blocked", at: us(T1) },
    })
    expect(snap([rec("blocked", T1, { kind: "weird" })])).not.toHaveProperty("kind")
    expect(snap([rec("blocked", T1, { kind: null })])).not.toHaveProperty("kind")
    expect(snap([rec("done", T1, { kind: "permission" })])).not.toHaveProperty("kind")
  })

  it("row 3: unknown root state -> idle, with its time", () => {
    expect(snap([rec("sleeping", T1)])).toEqual({
      state: "idle",
      state_at: us(T1),
      root: { state: "idle", at: us(T1) },
    })
  })

  it("row 3: child records count only when blocked or error", () => {
    expect(snap([rec("working", T1), rec("blocked", T2, { id: "c1", kind: "question" })])).toMatchObject({
      state: "blocked",
      kind: "question",
      state_at: us(T2),
    })
    expect(snap([rec("working", T1), rec("error", T2, { id: "c1" })])).toMatchObject({ state: "error" })
  })

  it("row 3: a stale child error under a newer root done -> done", () => {
    expect(snap([rec("error", T1, { id: "c1" }), rec("done", T2)])).toMatchObject({ state: "done", state_at: us(T2) })
  })

  it("tie: equal updated_at goes blocked > error > root, whatever the input order", () => {
    const root = rec("done", T1)
    const err = rec("error", T1, { id: "c1" })
    const blk = rec("blocked", T1, { id: "c2", kind: "auth" })
    for (const records of [
      [root, err, blk],
      [blk, err, root],
      [err, root, blk],
    ])
      expect(snap(records)).toMatchObject({ state: "blocked", kind: "auth" })
    expect(snap([root, err]).state).toBe("error")
    expect(snap([err, root]).state).toBe("error")
  })

  it("tie: root blocked loses to child blocked and to child error; alone it keeps its kind", () => {
    const rootBlocked = rec("blocked", T1, { kind: "question" })
    const childBlocked = rec("blocked", T1, { id: "c1", kind: "permission" })
    const childError = rec("error", T1, { id: "c2" })
    for (const records of [
      [rootBlocked, childBlocked],
      [childBlocked, rootBlocked],
    ])
      expect(snap(records)).toMatchObject({ state: "blocked", kind: "permission" })
    for (const records of [
      [rootBlocked, childError],
      [childError, rootBlocked],
    ]) {
      const d = snap(records)
      expect(d).toMatchObject({ state: "error", state_at: us(T1) })
      expect(d).not.toHaveProperty("kind")
    }
    expect(snap([rootBlocked])).toMatchObject({ state: "blocked", kind: "question" })
  })

  it("tie: two child blocked records at one instant pick the lower record id, whatever the order", () => {
    const a = rec("blocked", T1, { id: "a", kind: "question" })
    const b = rec("blocked", T1, { id: "b", kind: "permission" })
    expect(snap([a, b])).toMatchObject({ kind: "question" })
    expect(snap([b, a])).toMatchObject({ kind: "question" })
  })

  it("ties compare instants, not strings, across offsets and precision", () => {
    expect(
      snap([rec("done", "2026-11-28T08:00:00.5+07:00"), rec("error", "2026-11-28T01:00:00.500000Z", { id: "c" })])
        .state,
    ).toBe("error")
    expect(
      snap([
        rec("working", "2026-11-29T00:34:13.51543+07:00"),
        rec("blocked", "2026-11-29T00:34:13.515431+07:00", { id: "c" }),
      ]),
    ).toMatchObject({ state: "blocked", state_at: us("2026-11-29T00:34:13.515431+07:00") })
  })

  it("root view: absent -> null; explicit idle; a root working masked by a newer child stays visible", () => {
    expect(snap([rec("blocked", T2, { id: "c1" })]).root).toBeNull()
    expect(snap([rec("idle", T1, { id: "" })]).root).toEqual({ state: "idle", at: us(T1) })
    for (const childState of ["blocked", "error"]) {
      const d = snap([rec("working", T1), rec(childState, T2, { id: "c1" })])
      expect(d.state).toBe(childState)
      expect(d.root).toEqual({ state: "working", at: us(T1) })
    }
  })

  it("row 4: no records -> idle, null state_at", () => {
    expect(snap([])).toEqual({ state: "idle", state_at: null, root: null })
  })

  it("row 4: records present but none eligible -> idle, null state_at", () => {
    expect(snap([rec("working", T2, { id: "c1" }), rec("done", T2, { id: "c2" })])).toEqual({
      state: "idle",
      state_at: null,
      root: null,
    })
    expect(snap([rec("done", "not a time")])).toEqual({ state: "idle", state_at: null, root: null })
  })
})

describe("deriveState app and msg", () => {
  it("returns app and msg of the picked record", () => {
    expect(
      snap([
        rec("working", T1, { app: "root-app", msg: "root-msg" }),
        rec("blocked", T2, { id: "c", app: "a", msg: "m" }),
      ]),
    ).toMatchObject({ state: "blocked", app: "a", msg: "m" })
    expect(
      snap([rec("done", T2, { app: "pi", msg: "finished" }), rec("error", T1, { id: "c", app: "x" })]),
    ).toMatchObject({
      state: "done",
      app: "pi",
      msg: "finished",
    })
  })

  it("omits app and msg when the picked record has none or a non-string; none eligible has none", () => {
    expect(snap([rec("done", T1)])).not.toHaveProperty("app")
    const d = snap([rec("done", T1, { app: 3, msg: null })])
    expect(d).not.toHaveProperty("app")
    expect(d).not.toHaveProperty("msg")
    expect(snap([])).not.toHaveProperty("msg")
  })
})
