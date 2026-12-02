import { Data } from "effect"
import type { ErrorPayload } from "../../shared/error-payload.js"

const MR_ERROR_CODES = ["INVALID_ARGUMENT", "NOT_FOUND", "FORGE_UNAVAILABLE", "FORGE_ERROR"] as const

type MrErrorCode = (typeof MR_ERROR_CODES)[number]

const CLI_EXIT: { readonly [C in MrErrorCode]: number } = {
  INVALID_ARGUMENT: 2,
  NOT_FOUND: 1,
  FORGE_UNAVAILABLE: 4,
  FORGE_ERROR: 1,
}

export class MrError extends Data.TaggedError("MrError")<{
  readonly code: MrErrorCode
  readonly message: string
}> {
  get exit(): number {
    return CLI_EXIT[this.code]
  }
  get payload(): ErrorPayload {
    return { code: this.code, message: this.message, hints: [] }
  }
}
