#!/usr/bin/env node
import { NodeRuntime, NodeServices } from "@effect/platform-node"
import { Effect, Result } from "effect"
import { Command } from "effect/cli"
import { agentCommand, runCli } from "./agent/cli.js"
import { appLayer, detectRuntime } from "./app/layers.js"
import { mcpCommand } from "./mcp/server.js"

const detected = Result.map(detectRuntime(process.env), (d) => ({ callerId: d.callerId, layer: appLayer(d) }))

const lak = Command.make("lak").pipe(Command.withSubcommands([agentCommand(detected), mcpCommand(process.env)]))

runCli(lak, process.argv.slice(2)).pipe(
  Effect.flatMap((code) => Effect.sync(() => (process.exitCode = code))),
  Effect.provide(NodeServices.layer),
  NodeRuntime.runMain,
)
