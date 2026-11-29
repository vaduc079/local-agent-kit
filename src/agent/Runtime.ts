import { Context, type Effect, type Stream } from "effect"
import type { RexRead } from "./domain/derive-state.js"
import type { AgentError } from "./domain/errors.js"
import type { Observation, RuntimeInfo } from "./domain/model.js"

export interface Gone {
  readonly gone: true
}

export interface LaunchInput {
  /** The caller's session, from `locate`. */
  readonly session: string
  readonly cwd: string
  readonly label: string
  readonly argv: ReadonlyArray<string>
}

/**
 * Where agents run. Domain terms only; every failure is an `AgentError`: `NOT_FOUND` for a missing
 * target, `RUNTIME_UNAVAILABLE` when the runtime is unreachable, `RUNTIME_ERROR` otherwise.
 */
export interface RuntimeShape {
  /** The block's location from its id alone, or `gone` when the runtime has no such block. */
  readonly locate: (id: string) => Effect.Effect<RuntimeInfo | Gone, AgentError>
  /**
   * Start `argv` in a new pane of `session`. Any failure after the runtime was asked to start it is a
   * `RUNTIME_ERROR` that says the agent may have started (with `launched` set).
   */
  readonly launch: (input: LaunchInput) => Effect.Effect<RuntimeInfo, AgentError>
  /** One snapshot. A missing block fails `NOT_FOUND` when the runtime says so mid-call, else reads `gone`. */
  readonly read: (at: RuntimeInfo) => Effect.Effect<RexRead, AgentError>
  /** Snapshot first, then one observation per report. Closing the stream's scope stops the watch. */
  readonly watch: (at: RuntimeInfo) => Stream.Stream<Observation, AgentError>
  readonly typeText: (at: RuntimeInfo, text: string) => Effect.Effect<void, AgentError>
  readonly pressEnter: (at: RuntimeInfo) => Effect.Effect<void, AgentError>
  /** Closes the block only. A block that is already gone succeeds. */
  readonly close: (id: string) => Effect.Effect<void, AgentError>
}

export class Runtime extends Context.Service<Runtime, RuntimeShape>()("lak/agent/Runtime") {}
