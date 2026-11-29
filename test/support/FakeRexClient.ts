import { Effect, Layer } from "effect"
import { RexClient, type RexClientShape } from "../../src/integrations/rex/client.js"

const METHODS = [
  "blockInspect",
  "windowNew",
  "muteWindow",
  "sendText",
  "sendKey",
  "blockClose",
  "readState",
  "watchBlock",
] as const satisfies ReadonlyArray<keyof RexClientShape>

export interface RexCall {
  readonly method: (typeof METHODS)[number]
  readonly args: ReadonlyArray<unknown>
}

type Method = (...args: ReadonlyArray<unknown>) => unknown

/** A `RexClient` whose methods are the ones in `impl`; calling any other one is a test bug and dies. */
export const makeFakeRexClient = (impl: Partial<RexClientShape>) => {
  const calls: Array<RexCall> = []
  const client = Object.fromEntries(
    METHODS.map((method) => [
      method,
      (...args: ReadonlyArray<unknown>) => {
        calls.push({ method, args })
        const scripted = impl[method] as Method | undefined
        return scripted === undefined ? Effect.die(`FakeRexClient.${method} is not scripted`) : scripted(...args)
      },
    ]),
  ) as unknown as RexClientShape
  return { calls, layer: Layer.succeed(RexClient, client) }
}
