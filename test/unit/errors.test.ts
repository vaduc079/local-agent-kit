import { describe, expect, it } from "@effect/vitest"
import { Schema } from "effect"
import {
  agentError,
  AgentError,
  cliExit,
  ERROR_CODES,
  ErrorPayload,
  type ErrorCode,
} from "../../src/agent/domain/errors.js"
import { nextSteps } from "../../src/agent/domain/next-steps.js"

describe("errors", () => {
  it("has exactly the §5 code set, without the dropped v3 codes", () => {
    expect([...ERROR_CODES].toSorted()).toEqual(
      [
        "BLOCKED",
        "INVALID_ARGUMENT",
        "NOT_FOUND",
        "NOT_LIVE",
        "RUNTIME_ERROR",
        "RUNTIME_NOT_DETECTED",
        "RUNTIME_UNAVAILABLE",
        "SEND_UNCERTAIN",
      ].toSorted(),
    )
    for (const gone of ["NOT_IN_REX", "ALREADY_LIVE", "HARNESS_ID_UNKNOWN"]) expect(ERROR_CODES).not.toContain(gone)
  })

  it("maps every code to its CLI exit", () => {
    expect(Object.fromEntries(ERROR_CODES.map((c) => [c, cliExit(c)]))).toEqual({
      INVALID_ARGUMENT: 2,
      NOT_FOUND: 1,
      BLOCKED: 1,
      NOT_LIVE: 1,
      SEND_UNCERTAIN: 1,
      RUNTIME_NOT_DETECTED: 1,
      RUNTIME_UNAVAILABLE: 4,
      RUNTIME_ERROR: 1,
    })
  })

  it("carries code, message and hints", () => {
    const e = new AgentError({ code: "BLOCKED", message: "m", hints: ["h"] })
    expect(e.payload).toEqual({ code: "BLOCKED", message: "m", hints: ["h"] })
    expect(agentError("RUNTIME_UNAVAILABLE", "m").exit).toBe(4)
    expect(agentError("NOT_FOUND", "m").payload).toEqual({ code: "NOT_FOUND", message: "m", hints: [] })
  })

  it("the payload requires hints and decodes", () => {
    expect(Schema.decodeUnknownSync(ErrorPayload)({ code: "NOT_FOUND", message: "m", hints: [] })).toEqual({
      code: "NOT_FOUND",
      message: "m",
      hints: [],
    })
    expect(() => Schema.decodeUnknownSync(ErrorPayload)({ code: "NOT_FOUND", message: "m" })).toThrow()
  })

  it("RUNTIME_NOT_DETECTED has empty hints and empty next steps", () => {
    expect(agentError("RUNTIME_NOT_DETECTED", "m").hints).toEqual([])
    expect(nextSteps({ _tag: "Error", error: { code: "RUNTIME_NOT_DETECTED" } })).toEqual([])
  })

  it("rejects an unknown code at compile time", () => {
    // @ts-expect-error "NOPE" is not an ErrorCode
    const bad: ErrorCode = "NOPE"
    // @ts-expect-error "NOPE" is not an ErrorCode
    cliExit("NOPE")
    // @ts-expect-error "NOPE" is not an ErrorCode
    void new AgentError({ code: "NOPE", message: "m", hints: [] })
    // @ts-expect-error "NOPE" is not an ErrorCode
    void agentError("NOPE", "m")
    expect(bad).toBe("NOPE")
  })
})
