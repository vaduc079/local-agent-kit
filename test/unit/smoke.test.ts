import { describe, expect, it } from "@effect/vitest"
import { Effect } from "effect"

describe("test stack", () => {
  it.effect("runs an Effect", () =>
    Effect.gen(function* () {
      const n = yield* Effect.succeed(1 + 1)
      expect(n).toBe(2)
    }),
  )
})
