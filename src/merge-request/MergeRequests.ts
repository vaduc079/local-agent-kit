import { Context, Effect, Layer, Schema } from "effect"
import type { MrError } from "./domain/errors.js"
import { type Baseline, Cursor, type InspectInput, type InspectOutput, type MergeVerdict } from "./domain/model.js"
import { nextSteps, type NextStep } from "./domain/next-steps.js"
import { Forge } from "./Forge.js"

type WithNext<A extends { readonly hints: unknown }> = Omit<A, "hints"> & { readonly next: ReadonlyArray<NextStep> }

export interface MergeRequestsShape {
  readonly inspect: (input: InspectInput) => Effect.Effect<WithNext<InspectOutput>, MrError>
}

export class MergeRequests extends Context.Service<MergeRequests, MergeRequestsShape>()(
  "lak/merge-request/MergeRequests",
) {}

const SNIPPET_CHARS = 120

export const mergeRequestsLayer: Layer.Layer<MergeRequests, never, Forge> = Layer.effect(
  MergeRequests,
  Effect.gen(function* () {
    const forge = yield* Forge

    return MergeRequests.of({
      inspect: ({ url }) =>
        Effect.gen(function* () {
          const mr = yield* forge.read(url)
          // Placeholders until the merge verdict and change detection land.
          const merge: MergeVerdict = { verdict: "WAITING", reason: "merge verdict not computed yet" }
          const baseline: Baseline = {
            head: mr.head,
            pipeline: null,
            conflicts: false,
            mergeable: false,
            notes_through: null,
          }
          const since = yield* Schema.encodeEffect(Cursor)(baseline).pipe(Effect.orDie)
          return {
            url: url.url,
            state: mr.state,
            draft: mr.draft,
            head: mr.head,
            merge,
            pipeline: mr.pipeline,
            approvals: mr.approvals,
            unresolved_threads: mr.unresolved_threads.map((t) => ({
              author: t.author,
              by_you: t.author === mr.username,
              path: t.path,
              snippet: t.body.slice(0, SNIPPET_CHARS),
              url: t.url,
            })),
            since,
            next: nextSteps({ _tag: "Inspect", url: url.url, since }),
          }
        }),
    })
  }),
)
