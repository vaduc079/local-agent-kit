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

  it("carries code, message and typed next steps built from the ErrorOutcome", () => {
    const e = agentError(
      { code: "BLOCKED", id: "block:1", kind: "permission", state_at: "2026-11-28T01:15:02.120000Z" },
      "m",
    )
    expect(e.code).toBe("BLOCKED")
    expect(e.next).toEqual(
      nextSteps({
        _tag: "Error",
        error: { code: "BLOCKED", id: "block:1", kind: "permission", state_at: "2026-11-28T01:15:02.120000Z" },
      }),
    )
    expect(e).not.toHaveProperty("hints")
    expect(agentError({ code: "RUNTIME_UNAVAILABLE" }, "m").exit).toBe(4)
  })

  it("keeps the facts an entry point needs to render, and produces the wire payload from next", () => {
    const e = agentError({ code: "NOT_LIVE", id: "block:1" }, "m")
    expect(e.next).toMatchObject([{ _tag: "Run", verb: "close", id: "block:1" }])
    const payload = e.payload((s) => (s._tag === "Run" ? `lak agent ${s.verb} ${s.id}` : s.text))
    expect(payload).toEqual({ code: "NOT_LIVE", message: "m", hints: ["lak agent close block:1"] })
    expect(Schema.decodeUnknownSync(ErrorPayload)(payload)).toEqual(payload)
  })

  it("the payload requires hints and decodes", () => {
    expect(() => Schema.decodeUnknownSync(ErrorPayload)({ code: "NOT_FOUND", message: "m" })).toThrow()
  })

  it("RUNTIME_NOT_DETECTED, NOT_FOUND, INVALID_ARGUMENT and a plain RUNTIME_ERROR carry next: []", () => {
    for (const code of ["RUNTIME_NOT_DETECTED", "NOT_FOUND", "INVALID_ARGUMENT", "RUNTIME_ERROR"] as const)
      expect(agentError({ code }, "m").next, code).toEqual([])
    expect(agentError({ code: "RUNTIME_NOT_DETECTED" }, "m").payload(() => "x").hints).toEqual([])
  })

  it("rejects an unknown code at compile time", () => {
    // @ts-expect-error "NOPE" is not an ErrorCode
    const bad: ErrorCode = "NOPE"
    // @ts-expect-error "NOPE" is not an ErrorCode
    cliExit("NOPE")
    // @ts-expect-error "NOPE" is not an ErrorCode
    void new AgentError({ code: "NOPE", message: "m", next: [] })
    // @ts-expect-error "NOPE" is not an ErrorCode
    void agentError({ code: "NOPE" }, "m")
    expect(bad).toBe("NOPE")
  })
})
