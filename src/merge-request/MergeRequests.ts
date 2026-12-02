import { Context, Effect, Layer, Schema } from "effect"
import type { MrError } from "./domain/errors.js"
import { baselineOf, snippet } from "./domain/changes.js"
import { decide } from "./domain/merge-verdict.js"
import { Cursor, type InspectInput, type InspectOutput, type WatchInput, type WatchOutput } from "./domain/model.js"
import { nextSteps, type WithNext } from "./domain/next-steps.js"
import { Forge } from "./Forge.js"
import { watch } from "./watch.js"

export interface MergeRequestsShape {
  readonly inspect: (input: InspectInput) => Effect.Effect<WithNext<InspectOutput>, MrError>
  readonly watch: (input: WatchInput) => Effect.Effect<WithNext<WatchOutput>, MrError>
}

export class MergeRequests extends Context.Service<MergeRequests, MergeRequestsShape>()(
  "lak/merge-request/MergeRequests",
) {}

export const mergeRequestsLayer: Layer.Layer<MergeRequests, never, Forge> = Layer.effect(
  MergeRequests,
  Effect.gen(function* () {
    const forge = yield* Forge

    return MergeRequests.of({
      inspect: ({ url }) =>
        Effect.gen(function* () {
          const mr = yield* forge.read(url)
          const since = yield* Schema.encodeEffect(Cursor)(baselineOf(mr)).pipe(Effect.orDie)
          return {
            url: url.url,
            state: mr.state,
            draft: mr.draft,
            head: mr.head,
            merge: decide(mr),
            pipeline: mr.pipeline,
            approvals: mr.approvals,
            unresolved_threads: mr.unresolved_threads.map((t) => ({
              author: t.author,
              by_you: t.author === mr.username,
              path: t.path,
              snippet: snippet(t.body),
              url: t.url,
            })),
            since,
            next: nextSteps({
              _tag: "Inspect",
              url: url.url,
              since,
              ended: mr.state === "merged" || mr.state === "closed",
            }),
          }
        }),
      watch: (input) => watch(input).pipe(Effect.provideService(Forge, forge)),
    })
  }),
)
