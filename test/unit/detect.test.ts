import { NodeServices } from "@effect/platform-node"
import { describe, expect, it } from "vitest"
import { Effect, Layer, Result } from "effect"
import { Agents } from "../../src/agent/Agents.js"
import { Runtime } from "../../src/agent/Runtime.js"
import { appLayer, detectRuntime } from "../../src/app/layers.js"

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

describe("appLayer", () => {
  it("builds Agents and Runtime on the detected runtime without calling it", async () => {
    const detected = Result.getOrThrow(detectRuntime({ REX_BLOCK: "block:01a2" }))
    const services = Effect.gen(function* () {
      return [yield* Agents, yield* Runtime]
    }).pipe(Effect.provide(Layer.provide(appLayer(detected), NodeServices.layer)))
    expect(await Effect.runPromise(services)).toHaveLength(2)
  })
})
