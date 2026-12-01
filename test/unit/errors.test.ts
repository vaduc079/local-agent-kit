import { describe, expect, it } from "@effect/vitest"
import { Schema } from "effect"
import { agentError, AgentError, ERROR_CODES, ErrorPayload } from "../../src/agent/domain/errors.js"

describe("errors", () => {
  it("maps every code to its CLI exit", () => {
    const exits = Object.fromEntries(
      ERROR_CODES.map((c) => [c, new AgentError({ code: c, message: "m", next: [] }).exit]),
    )
    expect(exits).toEqual({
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
    expect(e.next).toMatchObject([
      { _tag: "Run", verb: "type", id: "block:1" },
      { _tag: "Run", verb: "wait", id: "block:1", since: "2026-11-28T01:15:02.120000Z" },
    ])
    expect(e).not.toHaveProperty("hints")
  })

  it("produces the wire payload from next, a Run as its text then its command", () => {
    const e = agentError({ code: "NOT_LIVE", id: "block:1" }, "m")
    const payload = e.payload((s) => (s._tag === "Run" ? [s.text, `lak agent ${s.verb} ${s.id}`] : [s.text]))
    expect(payload).toEqual({
      code: "NOT_LIVE",
      message: "m",
      hints: ["Its CLI has quit. To close the pane, you can run:", "lak agent close block:1"],
    })
    expect(Schema.decodeUnknownSync(ErrorPayload)(payload)).toEqual(payload)
  })

  it("the payload requires hints and decodes", () => {
    expect(() => Schema.decodeUnknownSync(ErrorPayload)({ code: "NOT_FOUND", message: "m" })).toThrow()
  })

  it("RUNTIME_NOT_DETECTED carries no next steps and an empty hints array", () => {
    const e = agentError({ code: "RUNTIME_NOT_DETECTED" }, "m")
    expect(e.next).toEqual([])
    expect(e.payload(() => ["x"]).hints).toEqual([])
  })

  it("rejects an unknown code at compile time", () => {
    // @ts-expect-error "NOPE" is not an ErrorCode
    void new AgentError({ code: "NOPE", message: "m", next: [] })
    // @ts-expect-error "NOPE" is not an ErrorCode
    void agentError({ code: "NOPE" }, "m")
  })
})
