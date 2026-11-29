import { parseTimestamp } from "../../shared/time.js"
import { Result } from "effect"
import { rexState, type Derived } from "./derive-state.js"
import { isBlockedKind, type BlockedKind, type Observation, type State, type WaitReason } from "./model.js"

/** `since` is the cursor for the next wait (epoch µs). */
export type WakeDecision =
  | {
      readonly wake: true
      readonly reason: WaitReason
      readonly state: State
      /** Epoch µs, or null when the wake has no timestamp. */
      readonly state_at: number | null
      readonly kind?: BlockedKind
      readonly exit_code?: number
      readonly since: number
    }
  | { readonly wake: false }

export interface DecideWakeInput {
  readonly derived: Derived
  /** Input `since` (epoch µs), null when omitted. */
  readonly since: number | null
  /** `T_req`: the clock read (epoch µs) before the `rex do` that produced this snapshot. */
  readonly requestedAt: number
  /** Newest root `working` time (epoch µs) this `wait` has seen, null when none. */
  readonly workingAt: number | null
}

export const decideWake = ({ derived, since, requestedAt, workingAt }: DecideWakeInput): WakeDecision => {
  const cursor = Math.max(requestedAt, derived.state_at ?? requestedAt)
  const woke = (reason: WaitReason): WakeDecision => ({
    wake: true,
    reason,
    state: derived.state,
    state_at: derived.state_at,
    ...(derived.kind === undefined ? {} : { kind: derived.kind }),
    ...(derived.exit_code === undefined ? {} : { exit_code: derived.exit_code }),
    since: cursor,
  })
  switch (derived.state) {
    case "exited":
    case "closed":
      return woke(derived.state)
    case "done":
    case "blocked":
    case "error":
      return since === null || (derived.state_at !== null && derived.state_at > since)
        ? woke(derived.state)
        : { wake: false }
    case "idle":
      return workingAt !== null && derived.root?.state === "idle" && derived.root.at > workingAt
        ? woke("aborted")
        : { wake: false }
    case "working":
      return { wake: false }
  }
}

type Event = Exclude<Observation, { readonly type: "snapshot" } | { readonly type: "error" }>

export interface WakeOnEventInput {
  readonly event: Event
  readonly since: number | null
  /** Newest root `working` time (epoch µs) this wait saw before this event, null when none. */
  readonly workingAt: number | null
  /** The clock (epoch µs), the cursor for `exited` and `closed`. */
  readonly now: number
}

export type EventWake = WakeDecision & { readonly workingAt: number | null }

/** Each event is judged alone: a held-back event can predate the snapshot yet still be newer than `since`. */
export const wakeOnEvent = ({ event, since, workingAt, now }: WakeOnEventInput): EventWake => {
  switch (event.type) {
    case "exited":
      return {
        wake: true,
        reason: "exited",
        state: "exited",
        state_at: null,
        ...(typeof event.exit_code === "number" ? { exit_code: event.exit_code } : {}),
        since: now,
        workingAt,
      }
    case "closed":
      return { wake: true, reason: "closed", state: "closed", state_at: null, since: now, workingAt }
    case "status": {
      const isRoot = event.id === ""
      const state = rexState(event.record.state)
      const at = parseTimestamp(event.record.updated_at)
      if (Result.isFailure(at)) return { wake: false, workingAt }
      if (isRoot && state === "working")
        return { wake: false, workingAt: Math.max(workingAt ?? at.success, at.success) }
      const quiet = { wake: false, workingAt } as const
      if (since !== null && at.success <= since) return quiet
      const wakeAt = (reason: WaitReason, kind?: BlockedKind): EventWake => ({
        wake: true,
        reason,
        state,
        state_at: at.success,
        ...(kind === undefined ? {} : { kind }),
        since: at.success,
        workingAt,
      })
      if (state === "done" && isRoot) return wakeAt("done")
      if (state === "blocked" || state === "error") {
        const kind = event.record.kind
        return state === "blocked" && isBlockedKind(kind) ? wakeAt("blocked", kind) : wakeAt(state)
      }
      return isRoot && state === "idle" && workingAt !== null && at.success > workingAt ? wakeAt("aborted") : quiet
    }
  }
}
