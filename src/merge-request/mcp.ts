import { Effect, Layer, Schema } from "effect"
import { McpServer } from "effect/ai"
import { tool } from "../shared/mcp.js"
import { MrError, MrErrorPayload } from "./domain/errors.js"
import { InspectInput, InspectOutput } from "./domain/model.js"
import type { InspectNextStep } from "./domain/next-steps.js"
import { MergeRequests } from "./MergeRequests.js"

const renderHint = (step: InspectNextStep): ReadonlyArray<string> => {
  if (step._tag === "Say") return [step.text]
  // MCP has no watch tool, so a watch step renders as the CLI command.
  return [step.text, `lak mr watch ${step.url} --since ${step.since}`]
}

export const mrTools: Layer.Layer<never, never, McpServer.McpServer | MergeRequests> = Layer.effectDiscard(
  Effect.gen(function* () {
    const server = yield* McpServer.McpServer
    const mergeRequests = yield* MergeRequests
    yield* server.addTool(
      tool({
        name: "mr_inspect",
        description:
          "Show a GitLab merge request's state, head, pipeline, approvals, unresolved threads and merge verdict now. Returns since for `lak mr watch`.",
        input: InspectInput,
        output: InspectOutput,
        error: MrErrorPayload,
        handle: (args) =>
          Schema.decodeUnknownEffect(InspectInput)(args).pipe(
            Effect.mapError((e) => new MrError({ code: "INVALID_ARGUMENT", message: e.message })),
            Effect.flatMap(mergeRequests.inspect),
            Effect.mapBoth({
              onFailure: (e) => e.payload,
              onSuccess: ({ next, ...out }) => ({ ...out, hints: next.flatMap(renderHint) }),
            }),
          ),
      }),
    )
  }),
)
