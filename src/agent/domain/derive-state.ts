import { Result, Schema } from "effect"
import { parseTimestamp } from "../../shared/time.js"
import { BlockedKind, type RexRecord, type RexSnapshot, type State } from "./model.js"

/** One block's read: a `read-state.lua` snapshot, or gone (Rex `not_found` / `session_not_found`). */
export type RexRead = RexSnapshot | { readonly gone: true }

export interface RootView {
  readonly state: State
  /** Epoch µs. */
  readonly at: number
}

export interface Derived {
  readonly state: State
  /** Epoch µs, or null when the state has no time. */
  readonly state_at: number | null
  readonly kind?: BlockedKind
  readonly exit_code?: number
  /** `app` and `msg` of the record that was picked (§3), when it reports a string. */
  readonly app?: string
  readonly msg?: string
  /**
   * The root record's own view (id absent or `""`), whatever the derivation picked; null when the
   * snapshot has no usable root record (and for `closed` and `exited`). Unknown root states map to `idle`.
   */
  readonly root: RootView | null
}

const RexStates: ReadonlySet<string> = new Set(["idle", "working", "done", "blocked", "error"])
const isBlockedKind = Schema.is(BlockedKind)

/** An unknown Rex state counts as `idle` (§3). */
export const rexState = (s: string): State => (RexStates.has(s) ? (s as State) : "idle")

interface Candidate {
  readonly id: string
  readonly isRoot: boolean
  readonly state: State
  readonly at: number
  readonly record: RexRecord
}

/** §3 tie order at equal `updated_at`: child blocked > child error > root (any root state). */
const rank = (c: Candidate): number => (c.isRoot ? 1 : c.state === "blocked" ? 3 : 2)

/** Newest wins; then `rank`; then the lower record id, so the result never depends on input order. */
const beats = (c: Candidate, best: Candidate): boolean =>
  c.at !== best.at ? c.at > best.at : rank(c) !== rank(best) ? rank(c) > rank(best) : c.id < best.id

const candidate = (record: RexRecord): Candidate | null => {
  const id = record.id ?? ""
  const isRoot = id === ""
  const state = rexState(record.state)
  if (!isRoot && state !== "blocked" && state !== "error") return null
  const at = parseTimestamp(record.updated_at)
  if (Result.isFailure(at)) return null
  return { id, isRoot, state, at: at.success, record }
}

/** Derive an agent's state from one read, §3 rows 1–4, first match wins. Pure; runs on snapshots only. */
export const deriveState = (read: RexRead): Derived => {
  if ("gone" in read) return { state: "closed", state_at: null, root: null }

  if (read.child === null && read.last_exit !== null) {
    const code = read.last_exit.exit_code
    return { state: "exited", state_at: null, ...(typeof code === "number" ? { exit_code: code } : {}), root: null }
  }

  let best: Candidate | null = null
  let root: Candidate | null = null
  for (const r of read.records) {
    const c = candidate(r)
    if (c === null) continue
    if (best === null || beats(c, best)) best = c
    if (c.isRoot && (root === null || c.at > root.at)) root = c
  }
  const view = root === null ? null : { state: root.state, at: root.at }
  // No eligible record (none at all, or only non-blocking children): idle, no time (§3 row 4).
  if (best === null) return { state: "idle", state_at: null, root: view }

  const { kind, app, msg } = best.record
  return {
    state: best.state,
    state_at: best.at,
    ...(best.state === "blocked" && typeof kind === "string" && isBlockedKind(kind) ? { kind } : {}),
    ...(typeof app === "string" ? { app } : {}),
    ...(typeof msg === "string" ? { msg } : {}),
    root: view,
  }
}
