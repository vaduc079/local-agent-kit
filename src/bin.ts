#!/usr/bin/env node
import { NodeRuntime, NodeServices } from "@effect/platform-node"
import { Effect, Result } from "effect"
import { appLayer, detectRuntime } from "./app/layers.js"
import { rootCommand } from "./app/root-command.js"
import { runCli } from "./shared/cli.js"

const detected = Result.map(detectRuntime(process.env), (d) => ({ callerId: d.callerId, layer: appLayer(d) }))

runCli(rootCommand(detected, process.env), process.argv.slice(2)).pipe(
  Effect.flatMap((code) => Effect.sync(() => (process.exitCode = code))),
  Effect.provide(NodeServices.layer),
  NodeRuntime.runMain,
)
