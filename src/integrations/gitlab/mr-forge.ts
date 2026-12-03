import { Effect, Layer } from "effect"
import { MrError } from "../../merge-request/domain/errors.js"
import type { MrSnapshot } from "../../merge-request/domain/model.js"
import { Forge } from "../../merge-request/Forge.js"
import { type GlabCandidate, GlabClient, type GlabError, type GlabPipeline } from "./GlabClient.js"

const WEB = "https://gitlab.com"

const toMrError = (e: GlabError): MrError =>
  new MrError({
    code: e.kind === "not_found" ? "NOT_FOUND" : e.kind === "unavailable" ? "FORGE_UNAVAILABLE" : "FORGE_ERROR",
    message: e.message,
  })

/** `gid://gitlab/Ci::Pipeline/123` → 123. */
const gidNumber = (gid: string): string => gid.slice(gid.lastIndexOf("/") + 1)

const toPipeline = (p: GlabPipeline): NonNullable<MrSnapshot["pipeline"]> => {
  const url = `${WEB}${p.path}`
  return {
    id: Number(gidNumber(p.id)),
    status: p.status.toLowerCase(),
    url,
    finished_at: p.finishedAt,
    failed_jobs: p.jobs.nodes
      .filter((j) => j.status === "FAILED" && !j.allowFailure)
      // Bridge jobs have no page of their own.
      .map((j) => ({ name: j.name, url: j.webPath === null ? url : `${WEB}${j.webPath}` })),
    downstream: p.jobs.nodes
      .filter((j) => j.kind === "BRIDGE")
      // A manual bridge has started no pipeline yet, so its own status stands in.
      .map((j) => ({ job: j.name, status: (j.downstreamPipeline?.status ?? j.status ?? "created").toLowerCase() })),
  }
}

/**
 * The GitLab adapter: one `glab api graphql` read, plus a page request per extra notes or discussions page, a REST
 * call per merge-ref pipeline it must check, and one pipeline request when the head pipeline came from the fallback.
 */
export const glabForgeLayer: Layer.Layer<Forge, never, GlabClient> = Layer.effect(
  Forge,
  Effect.gen(function* () {
    const glab = yield* GlabClient

    return Forge.of({
      read: (ref, notesAfter) =>
        Effect.gen(function* () {
          const {
            username,
            projectHasPipelines,
            mergeRequest: mr,
          } = yield* glab.mergeRequest(ref.project, ref.iid, notesAfter)
          const head = mr.diffHeadSha
          const mergeRefs = new Set([`refs/merge-requests/${ref.iid}/merge`, `refs/merge-requests/${ref.iid}/train`])

          // GraphQL gives only a commit's first parent, and the head is the second, so each merge-ref candidate
          // costs one REST call.
          const testsHead = (p: Pick<GlabCandidate, "sha" | "ref">) =>
            Effect.gen(function* () {
              if (p.sha === head) return true
              if (p.ref === null || !mergeRefs.has(p.ref)) return false
              const parents = yield* glab.commitParents(ref.project, p.sha).pipe(
                // GitLab prunes old merge-ref commits; a missing one cannot test the head.
                Effect.catchIf(
                  (e) => e.kind === "not_found",
                  () => Effect.succeed<ReadonlyArray<string>>([]),
                ),
              )
              return parents.includes(head)
            })

          let pipeline: GlabPipeline | null = null
          if (mr.headPipeline !== null && (yield* testsHead(mr.headPipeline))) pipeline = mr.headPipeline
          // `headPipeline` is sometimes null although a pipeline ran on the head; the MR's pipeline list has it.
          if (pipeline === null && mr.state === "opened") {
            for (const candidate of mr.pipelines) {
              if (yield* testsHead(candidate)) {
                pipeline = yield* glab.pipeline(ref.project, ref.iid, candidate.id)
                break
              }
            }
          }

          const snapshot: MrSnapshot = {
            username,
            state: mr.state,
            draft: mr.draft,
            head,
            detailed_merge_status: mr.detailedMergeStatus.toLowerCase(),
            conflicts: mr.conflicts,
            pipeline: pipeline === null ? null : toPipeline(pipeline),
            project_has_pipelines: projectHasPipelines,
            approvals: {
              approved: mr.approved,
              approvals_left: mr.approvalsLeft ?? 0,
              approved_by: mr.approvedBy.nodes.map((u) => u.username),
            },
            unresolved_threads: mr.discussions
              .filter((d) => d.resolvable && !d.resolved)
              .flatMap((d) => d.notes.nodes.slice(0, 1))
              .map((n) => ({
                author: n.author?.username ?? "",
                path: n.position?.filePath ?? null,
                body: n.body,
                url: n.url,
              })),
            notes: mr.notes
              .filter((n) => !n.system)
              .map((n) => ({
                id: gidNumber(n.id),
                author: n.author?.username ?? "",
                path: n.position?.filePath ?? null,
                body: n.body,
                url: n.url,
                created_at: n.createdAt,
                // GitLab sets `lastEditedAt` to `createdAt` on a note never edited.
                edited_at: n.lastEditedAt === n.createdAt ? null : n.lastEditedAt,
                resolved_at: n.resolvedAt,
                thread: n.discussion?.resolvable === true ? (n.discussion.resolved ? "resolved" : "unresolved") : null,
              })),
          }
          return snapshot
        }).pipe(Effect.mapError(toMrError)),
    })
  }),
)
