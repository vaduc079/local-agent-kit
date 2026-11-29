import { parseTimestamp } from "../../shared/time.js"
import { Result } from "effect"
import { rexState, type Derived } from "./derive-state.js"
import type { BlockedKind, Observation, State, WaitReason } from "./model.js"

/** A wake carries what `wait` reports: the reason, the woken state, its time, and the cursor (`since`, epoch µs). */
export type WakeDecision =
  | {
      readonly wake: true
      readonly reason: WaitReason
      readonly state: State
      /** Epoch µs; null for `exited`, `closed`, and an `aborted` with no time. */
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
  /** True when this `wait` saw root `working` earlier (a snapshot or an event). */
  readonly sawWorking: boolean
}

const newerThan = (at: number, since: number | null): boolean => since === null || at > since

/**
 * §4 snapshot rule. Wakes on `exited` / `closed`; on `done` / `blocked` / `error` when `since` is null
 * or `state_at > since` (strict); and on `aborted`: this wait saw root `working`, and now both the
 * derived state and the root record itself are `idle`. A snapshot with no root record never aborts.
 * The cursor is `max(T_req, state_at)`, `T_req` when there is no time.
 */
export const decideWake = ({ derived, since, requestedAt, sawWorking }: DecideWakeInput): WakeDecision => {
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
      return derived.state_at !== null && newerThan(derived.state_at, since) ? woke(derived.state) : { wake: false }
    case "idle":
      return sawWorking && derived.root?.state === "idle" ? woke("aborted") : { wake: false }
    case "working":
      return { wake: false }
  }
}

/** A snapshot sets `sawWorking` from the root record's own state: a newer child `blocked` / `error` can mask root `working`. */
export const sawWorkingAfterSnapshot = (prev: boolean, derived: Derived): boolean =>
  prev || derived.root?.state === "working"

type Event = Exclude<Observation, { readonly type: "snapshot" } | { readonly type: "error" }>

export interface WakeOnEventInput {
  readonly event: Event
  readonly since: number | null
  /** Whether this wait saw root `working` before this event. */
  readonly sawWorking: boolean
  /** The clock (epoch µs), the cursor for `exited` and `closed`. */
  readonly now: number
}

/** `sawWorking` after the event: a root `working` report sets it, in a wake or not. */
export type EventWake = WakeDecision & { readonly sawWorking: boolean }

/**
 * §4 event rule, mirroring `rex-watch.lua`'s `WAKE` table plus `since`. Each event is judged alone.
 * Root is event `id == ""`; an unknown state counts as `idle`. `done` / `blocked` / `error` (root, or a
 * child `blocked` / `error`) wake when `since` is null or `updated_at > since`; root `idle` wakes
 * `aborted` the same way once root `working` was seen; `exited` and `closed` always wake with the
 * clock as cursor. The cursor of a status wake is the record's `updated_at`. An event older than the
 * snapshot but newer than `since` still wakes. A status whose `updated_at` does not parse is quiet.
 */
export const wakeOnEvent = ({ event, since, sawWorking, now }: WakeOnEventInput): EventWake => {
  switch (event.type) {
    case "exited":
      return {
        wake: true,
        reason: "exited",
        state: "exited",
        state_at: null,
        ...(typeof event.exit_code === "number" ? { exit_code: event.exit_code } : {}),
        since: now,
        sawWorking,
      }
    case "closed":
      return { wake: true, reason: "closed", state: "closed", state_at: null, since: now, sawWorking }
    case "status": {
      const isRoot = event.id === ""
      const state = rexState(event.record.state)
      const saw = sawWorking || (isRoot && state === "working")
      const quiet = { wake: false, sawWorking: saw } as const
      const at = parseTimestamp(event.record.updated_at)
      if (Result.isFailure(at) || !newerThan(at.success, since)) return quiet
      const wakeAt = (reason: WaitReason, kind?: BlockedKind): EventWake => ({
        wake: true,
        reason,
        state,
        state_at: at.success,
        ...(kind === undefined ? {} : { kind }),
        since: at.success,
        sawWorking: saw,
      })
      if (state === "done" && isRoot) return wakeAt("done")
      if (state === "blocked" || state === "error") {
        const kind = event.record.kind
        return state === "blocked" && (kind === "permission" || kind === "question" || kind === "auth")
          ? wakeAt("blocked", kind)
          : wakeAt(state)
      }
      return isRoot && state === "idle" && sawWorking ? wakeAt("aborted") : quiet
    }
  }
}
