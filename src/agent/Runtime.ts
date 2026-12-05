import { Context, type Effect, type Stream } from "effect"
import type { RexRead } from "./domain/derive-state.js"
import type { AgentError } from "./domain/errors.js"
import type { Observation, RuntimeInfo } from "./domain/model.js"

export interface Gone {
  readonly gone: true
}

interface LaunchInput {
  /** The caller's session, from `locate`. */
  readonly session: string
  readonly cwd: string
  readonly label: string
  readonly argv: ReadonlyArray<string>
}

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
  /**
   * A snapshot first when the initial read succeeds (else a `closed` or `error` line), then one
   * observation per report. Closing the stream's scope stops the watch.
   */
  readonly watch: (at: RuntimeInfo) => Stream.Stream<Observation, AgentError>
  readonly typeText: (at: RuntimeInfo, text: string) => Effect.Effect<void, AgentError>
  /** Pastes the text and presses Enter as one input. */
  readonly submitText: (at: RuntimeInfo, text: string) => Effect.Effect<void, AgentError>
  /** Closes the block only. `gone` when the runtime has no such block. */
  readonly close: (id: string) => Effect.Effect<Gone | undefined, AgentError>
}

export class Runtime extends Context.Service<Runtime, RuntimeShape>()("lak/agent/Runtime") {}
