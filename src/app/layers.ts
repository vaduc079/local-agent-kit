import { Layer, Result } from "effect"
import type { ChildProcessSpawner } from "effect/process/ChildProcessSpawner"
import { agentError, type AgentError } from "../agent/domain/errors.js"
import type { Runtime } from "../agent/Runtime.js"
import { rexRuntimeLayer } from "../integrations/rex/agent-runtime.js"
import { rexClientLayer } from "../integrations/rex/client.js"

export interface DetectedRuntime {
  /** The caller's own id in this runtime; `new` locates its session from it. */
  readonly callerId: string
  readonly layer: Layer.Layer<Runtime, never, ChildProcessSpawner>
}

/** A non-empty `REX_BLOCK` selects Rex; anything else is `RUNTIME_NOT_DETECTED` (§2). */
export const detectRuntime = (
  env: Readonly<Record<string, string | undefined>>,
): Result.Result<DetectedRuntime, AgentError> => {
  const block = env["REX_BLOCK"]
  return block === undefined || block === ""
    ? Result.fail(agentError({ code: "RUNTIME_NOT_DETECTED" }, "No runtime detected: REX_BLOCK is empty or unset."))
    : Result.succeed({ callerId: block, layer: Layer.provide(rexRuntimeLayer, rexClientLayer) })
}
