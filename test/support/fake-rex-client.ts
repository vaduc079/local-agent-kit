import { Effect, Layer, Stream } from "effect"
import { RexClient, type RexClientShape, type RexError } from "../../src/integrations/rex/RexClient.js"

interface RexCall {
  readonly method: keyof RexClientShape
  readonly args: ReadonlyArray<unknown>
}

/** A `RexClient` whose methods are the ones in `impl`; calling any other one is a test bug and dies. */
export const makeFakeRexClient = (impl: Partial<RexClientShape>) => {
  const calls: Array<RexCall> = []

  const effect =
    <Args extends ReadonlyArray<unknown>, A>(
      method: keyof RexClientShape,
      scripted: ((...args: Args) => Effect.Effect<A, RexError>) | undefined,
    ) =>
    (...args: Args): Effect.Effect<A, RexError> =>
      Effect.suspend(() => {
        calls.push({ method, args })
        return scripted === undefined ? Effect.die(`FakeRexClient.${method} is not scripted`) : scripted(...args)
      })

  const client: RexClientShape = {
    blockInspect: effect("blockInspect", impl.blockInspect),
    windowNew: effect("windowNew", impl.windowNew),
    muteWindow: effect("muteWindow", impl.muteWindow),
    sendText: effect("sendText", impl.sendText),
    submitText: effect("submitText", impl.submitText),
    blockClose: effect("blockClose", impl.blockClose),
    readState: effect("readState", impl.readState),
    watchBlock: (...args) =>
      Stream.suspend(() => {
        calls.push({ method: "watchBlock", args })
        return impl.watchBlock === undefined
          ? Stream.die("FakeRexClient.watchBlock is not scripted")
          : impl.watchBlock(...args)
      }),
  }
  return { calls, layer: Layer.succeed(RexClient, client) }
}
