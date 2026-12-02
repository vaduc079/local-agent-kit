import { Effect, Layer } from "effect"
import { MrError } from "../../src/merge-request/domain/errors.js"
import type { MrRef, MrSnapshot } from "../../src/merge-request/domain/model.js"
import { Forge } from "../../src/merge-request/Forge.js"
import { type MergeRequests, mergeRequestsLayer } from "../../src/merge-request/MergeRequests.js"

export const makeFakeForge = (reads: ReadonlyArray<MrSnapshot | MrError>) => {
  const calls: Array<{ readonly ref: MrRef; readonly notesAfter: string | undefined }> = []
  const forge = Layer.succeed(Forge, {
    read: (ref, notesAfter) =>
      Effect.suspend(() => {
        if (reads.length === 0) throw new Error("FakeForge.read is not scripted")
        const read = reads[Math.min(calls.length, reads.length - 1)]!
        calls.push({ ref, notesAfter })
        return read instanceof MrError ? Effect.fail(read) : Effect.succeed(read)
      }),
  })
  const layer: Layer.Layer<MergeRequests> = Layer.provide(mergeRequestsLayer, forge)
  return { layer, calls }
}
