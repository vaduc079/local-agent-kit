import { Effect, type Layer } from "effect"
import type { ChildProcessSpawner } from "effect/process/ChildProcessSpawner"
import { Command } from "effect/cli"
import { agentCommand, type DetectedServices } from "../agent/cli.js"
import { serveMcp } from "../mcp/server.js"
import { mrCommand } from "../merge-request/cli.js"
import type { MergeRequests } from "../merge-request/MergeRequests.js"
import { mrLayer } from "./layers.js"

/** `env` is read only when `mcp` runs. `mr` is a parameter so tests can pass a fake forge. */
export const rootCommand = (
  detected: DetectedServices,
  env: Readonly<Record<string, string | undefined>>,
  mr: Layer.Layer<MergeRequests, never, ChildProcessSpawner> = mrLayer,
) =>
  Command.make("lak").pipe(
    Command.withSubcommands([
      agentCommand(detected),
      mrCommand(mr),
      // Server startup fails only on invalid static server config, so it is a bug, not a CLI error.
      Command.make("mcp", {}, () => serveMcp(env).pipe(Effect.orDie)).pipe(
        Command.withDescription("Serve the agent tools over MCP on stdio."),
      ),
    ]),
  )
