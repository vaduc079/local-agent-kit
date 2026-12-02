import { Effect, Layer, Result } from "effect"
import type { ChildProcessSpawner } from "effect/process/ChildProcessSpawner"
import { type Agents, agentsLayer } from "../agent/Agents.js"
import { agentError, type AgentError } from "../agent/domain/errors.js"
import { harnessesLayer } from "../agent/Harness.js"
import type { Runtime } from "../agent/Runtime.js"
import { claudeHarness } from "../integrations/claude/agent-harness.js"
import { codexHarness } from "../integrations/codex/agent-harness.js"
import { piHarness } from "../integrations/pi/agent-harness.js"
import { rexRuntimeLayer } from "../integrations/rex/agent-runtime.js"
import { rexClientLayer } from "../integrations/rex/RexClient.js"
import { MrError } from "../merge-request/domain/errors.js"
import { Forge } from "../merge-request/Forge.js"
import { type MergeRequests, mergeRequestsLayer } from "../merge-request/MergeRequests.js"

export interface DetectedRuntime {
  /** The caller's own id in this runtime; `new` locates its session from it. */
  readonly callerId: string
  readonly layer: Layer.Layer<Runtime, never, ChildProcessSpawner>
}

export const detectRuntime = (
  env: Readonly<Record<string, string | undefined>>,
): Result.Result<DetectedRuntime, AgentError> => {
  const block = env["REX_BLOCK"]
  return block === undefined || block === ""
    ? Result.fail(agentError({ code: "RUNTIME_NOT_DETECTED" }, "No runtime detected: REX_BLOCK is empty or unset."))
    : Result.succeed({ callerId: block, layer: Layer.provide(rexRuntimeLayer, rexClientLayer) })
}

/** Agents for the verbs, plus Runtime for `wait`, both on the detected runtime. */
export const appLayer = (detected: DetectedRuntime): Layer.Layer<Agents | Runtime, never, ChildProcessSpawner> =>
  Layer.provideMerge(
    agentsLayer,
    Layer.merge(detected.layer, harnessesLayer({ claude: claudeHarness, codex: codexHarness, pi: piHarness })),
  )

// Placeholder until the GitLab adapter lands.
const forgeLayer = Layer.succeed(Forge, {
  read: () => Effect.fail(new MrError({ code: "FORGE_UNAVAILABLE", message: "No forge adapter is built yet." })),
})

export const mrLayer: Layer.Layer<MergeRequests> = Layer.provide(mergeRequestsLayer, forgeLayer)
