#!/usr/bin/env node
import { NodeRuntime, NodeServices } from "@effect/platform-node"
import { Effect, Result } from "effect"
import { Command } from "effect/cli"
import { agentCommand, runCli } from "./agent/cli.js"
import { appLayer, detectRuntime } from "./app/layers.js"
import { serveMcp } from "./mcp/server.js"

const detected = Result.map(detectRuntime(process.env), (d) => ({ callerId: d.callerId, layer: appLayer(d) }))

// Effect's only startup failure is invalid server config (cache hints, skills), so it is a bug, not a CLI error.
const mcp = Command.make("mcp", {}, () => serveMcp(process.env).pipe(Effect.orDie))

const lak = Command.make("lak").pipe(Command.withSubcommands([agentCommand(detected), mcp]))

runCli(lak, process.argv.slice(2)).pipe(
  Effect.flatMap((code) => Effect.sync(() => (process.exitCode = code))),
  Effect.provide(NodeServices.layer),
  NodeRuntime.runMain,
)
