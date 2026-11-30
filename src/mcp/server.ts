import { Effect, Layer, Result } from "effect"
import { McpProtocol, McpServer } from "effect/ai"
import { Command } from "effect/cli"
import { Agents } from "../agent/Agents.js"
import type { AgentError } from "../agent/domain/errors.js"
import { agentTools, type Caller } from "../agent/mcp.js"
import { appLayer, detectRuntime } from "../app/layers.js"

const INSTRUCTIONS =
  "local-agent-kit starts CLI agents (claude, codex, pi) in terminal windows and reports their lifecycle: idle, working, done, blocked, error, exited, closed. It keeps no records: keep the ids you get. It never reads what an agent produced; check that yourself. To be woken when an agent needs you, run `lak agent wait <id> --since <since>` as a background shell command, one per agent, and end your turn. A wait returns when an agent shows a new lifecycle state, not when your message is answered. Only one party should type into an agent at a time. Every result has hints with the next useful calls."

export const mcpServer = (caller: Result.Result<Caller, AgentError>) =>
  McpServer.layerStdio({
    name: "lak",
    version: "0.0.0",
    instructions: INSTRUCTIONS,
    protocols: [McpProtocol.v2025_11_25, McpProtocol.v2025_06_18],
    registrations: agentTools(caller),
  })

/** `lak mcp`: answers `initialize` and `tools/list` even when no runtime is detected (§2). */
const serveMcp = (env: Readonly<Record<string, string | undefined>>) =>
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

// Effect's only startup failure is invalid server config (cache hints, skills), so it is a bug, not a CLI error.
export const mcpCommand = (env: Readonly<Record<string, string | undefined>>) =>
  Command.make("mcp", {}, () => serveMcp(env).pipe(Effect.orDie)).pipe(
    Command.withDescription("Serve the agent tools over MCP on stdio."),
  )
