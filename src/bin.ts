#!/usr/bin/env node
import { NodeRuntime, NodeServices } from "@effect/platform-node"
import { Effect } from "effect"
import { Command } from "effect/cli"
import { serveMcp } from "./mcp/server.js"

const mcp = Command.make("mcp", {}, () => serveMcp(process.env))

const lak = Command.make("lak").pipe(Command.withSubcommands([mcp]))

lak.pipe(Command.run({ version: "0.0.0" }), Effect.provide(NodeServices.layer), NodeRuntime.runMain)
