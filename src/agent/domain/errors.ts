import { Data, Schema } from "effect"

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

/** Total by type: a missing or unknown key fails `tsc` (§5 error table). */
export const CLI_EXIT: { readonly [C in ErrorCode]: number } = {
  INVALID_ARGUMENT: 2,
  NOT_FOUND: 1,
  BLOCKED: 1,
  NOT_LIVE: 1,
  SEND_UNCERTAIN: 1,
  RUNTIME_NOT_DETECTED: 1,
  RUNTIME_UNAVAILABLE: 4,
  RUNTIME_ERROR: 1,
}

export const cliExit = (code: ErrorCode): number => CLI_EXIT[code]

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
  readonly hints: ReadonlyArray<string>
}> {
  get exit(): number {
    return cliExit(this.code)
  }
  get payload(): ErrorPayload {
    return { code: this.code, message: this.message, hints: this.hints }
  }
}

/** Build an error; `hints` defaults to none. The entry point renders next steps into `hints`. */
export const agentError = (code: ErrorCode, message: string, hints: ReadonlyArray<string> = []): AgentError =>
  new AgentError({ code, message, hints })
