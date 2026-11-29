import { Data, Schema } from "effect"
import { nextSteps, type ErrorOutcome, type NextStep } from "./next-steps.js"

export const ERROR_CODES = [
  "INVALID_ARGUMENT",
  "NOT_FOUND",
  "BLOCKED",
  "NOT_LIVE",
  "SEND_UNCERTAIN",
  "RUNTIME_NOT_DETECTED",
  "RUNTIME_UNAVAILABLE",
  "RUNTIME_ERROR",
] as const

export type ErrorCode = (typeof ERROR_CODES)[number]
export const ErrorCode = Schema.Literals(ERROR_CODES)

const CLI_EXIT: { readonly [C in ErrorCode]: number } = {
  INVALID_ARGUMENT: 2,
  NOT_FOUND: 1,
  BLOCKED: 1,
  NOT_LIVE: 1,
  SEND_UNCERTAIN: 1,
  RUNTIME_NOT_DETECTED: 1,
  RUNTIME_UNAVAILABLE: 4,
  RUNTIME_ERROR: 1,
}

/** Error payload: `{code, message, hints}`. `hints` is `[]` when there is none. */
export const ErrorPayload = Schema.Struct({
  code: ErrorCode,
  message: Schema.String,
  hints: Schema.Array(Schema.String),
})
export type ErrorPayload = typeof ErrorPayload.Type

export class AgentError extends Data.TaggedError("AgentError")<{
  readonly code: ErrorCode
  readonly message: string
  /** Typed next steps; an entry point renders them into the wire `hints`. */
  readonly next: ReadonlyArray<NextStep>
}> {
  get exit(): number {
    return CLI_EXIT[this.code]
  }
  payload(render: (step: NextStep) => ReadonlyArray<string>): ErrorPayload {
    return { code: this.code, message: this.message, hints: this.next.flatMap(render) }
  }
}

export const agentError = (outcome: ErrorOutcome, message: string): AgentError =>
  new AgentError({ code: outcome.code, message, next: nextSteps({ _tag: "Error", error: outcome }) })
