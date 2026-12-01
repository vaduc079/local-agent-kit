import { Effect, Layer, Result } from "effect"
import { McpProtocol, McpServer } from "effect/ai"
import { Agents } from "../agent/Agents.js"
import type { AgentError } from "../agent/domain/errors.js"
import { agentTools, type Caller } from "../agent/mcp.js"
import { appLayer, detectRuntime } from "../app/layers.js"

const INSTRUCTIONS =
  "Starts CLI agents (claude, codex, pi) in terminal windows, types into them, and reports their lifecycle: idle, working, done, blocked, error, exited, closed. It keeps no records and never reads their output. To be woken on a change, run `lak agent wait <id> --since <since>` in the background; there is no wait tool."

export const mcpServer = (caller: Result.Result<Caller, AgentError>) =>
  McpServer.layerStdio({
    name: "lak",
    version: "0.0.0",
    instructions: INSTRUCTIONS,
    protocols: [McpProtocol.v2025_11_25, McpProtocol.v2025_06_18],
    registrations: agentTools(caller),
  })

/** `lak mcp`: answers `initialize` and `tools/list` even when no runtime is detected. */
export const serveMcp = (env: Readonly<Record<string, string | undefined>>) =>
  Layer.launch(
    Result.match(detectRuntime(env), {
      onFailure: (e) => mcpServer(Result.fail(e)),
      onSuccess: (detected) =>
        Layer.unwrap(
          Effect.gen(function* () {
            return mcpServer(Result.succeed({ callerId: detected.callerId, agents: yield* Agents }))
          }),
        ).pipe(Layer.provide(appLayer(detected))),
    }),
  )
