import { describe, expect, it } from "vitest"
import { Result } from "effect"
import { detectRuntime } from "../../src/app/layers.js"

describe("detectRuntime", () => {
  it("selects Rex from a non-empty REX_BLOCK and keeps the caller's id", () => {
    const detected = detectRuntime({ REX_BLOCK: "block:01a2" })
    expect(Result.isSuccess(detected) && detected.success.callerId).toBe("block:01a2")
  })

  it.each([{ env: {} }, { env: { REX_BLOCK: "" } }])(
    "fails RUNTIME_NOT_DETECTED for $env, with no hints",
    ({ env }) => {
      const detected = detectRuntime(env)
      expect(Result.isFailure(detected) && { code: detected.failure.code, next: detected.failure.next }).toEqual({
        code: "RUNTIME_NOT_DETECTED",
        next: [],
      })
    },
  )
})
