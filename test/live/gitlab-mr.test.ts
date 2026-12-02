import { describe, expect } from "vitest"
import { it } from "@effect/vitest"
import { NodeServices } from "@effect/platform-node"
import { Effect, Layer, Schema } from "effect"
import { glabClientLayer } from "../../src/integrations/gitlab/GlabClient.js"
import { glabForgeLayer } from "../../src/integrations/gitlab/mr-forge.js"
import { MrRef, MrSnapshot } from "../../src/merge-request/domain/model.js"
import { Forge } from "../../src/merge-request/Forge.js"

// Reads one real merge request through the caller's `glab` login: LAK_LIVE_GITLAB_MR=<merge request URL>.
// @effect-diagnostics-next-line processEnv:off
const url = process.env["LAK_LIVE_GITLAB_MR"]

const forge = Layer.provide(glabForgeLayer, glabClientLayer).pipe(Layer.provide(NodeServices.layer))

describe.skipIf(url === undefined || url === "")("GitLab forge, live", () => {
  it.live(
    "reads the merge request into a snapshot that decodes",
    () =>
      Effect.gen(function* () {
        const ref = Schema.decodeSync(MrRef)(url!)
        const snapshot = yield* (yield* Forge).read(ref)
        expect(Schema.is(MrSnapshot)(snapshot)).toBe(true)
        // A redacted summary for the run log: no bodies, names or URLs.
        yield* Effect.log(
          JSON.stringify({
            state: snapshot.state,
            head: snapshot.head.slice(0, 8),
            detailed_merge_status: snapshot.detailed_merge_status,
            pipeline: snapshot.pipeline?.status ?? null,
            project_has_pipelines: snapshot.project_has_pipelines,
            approvals_left: snapshot.approvals.approvals_left,
            unresolved_threads: snapshot.unresolved_threads.length,
            notes: snapshot.notes.length,
          }),
        )
      }).pipe(Effect.provide(forge)),
    30_000,
  )
})
