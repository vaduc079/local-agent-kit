import { Effect } from "effect"
import { Command } from "effect/cli"
import { agentCommand, type DetectedServices } from "../agent/cli.js"
import { serveMcp } from "../mcp/server.js"

/** The `lak` root: `lak agent …` and `lak mcp`. `env` is read only when `mcp` runs. */
export const rootCommand = (detected: DetectedServices, env: Readonly<Record<string, string | undefined>>) =>
  Command.make("lak").pipe(
    Command.withSubcommands([
      agentCommand(detected),
      // Server startup fails only on invalid static server config, so it is a bug, not a CLI error.
      Command.make("mcp", {}, () => serveMcp(env).pipe(Effect.orDie)).pipe(
        Command.withDescription("Serve the agent tools over MCP on stdio."),
      ),
    ]),
  )
