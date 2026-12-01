import { assert, describe, expect, it } from "@effect/vitest"
import { Effect, Fiber, Layer, Result, Sink, Stream } from "effect"
import * as Stdio from "effect/Stdio"
import { Agents, agentsLayer, type AgentsShape } from "../../../src/agent/Agents.js"
import { agentError } from "../../../src/agent/domain/errors.js"
import type { Caller } from "../../../src/agent/mcp.js"
import { detectRuntime } from "../../../src/app/layers.js"
import { Harnesses } from "../../../src/agent/Harness.js"
import { mcpServer } from "../../../src/mcp/server.js"
import { makeFakeRuntime } from "../../support/fake-runtime.js"

const RUNTIME = { name: "rex", session: "session:S", window: "window:W", block: "block:B" } as const
const SINCE = "2026-11-28T01:15:02.120000Z"

const unexpected = () => Effect.die("unexpected call")
const stubAgents = (methods: Partial<AgentsShape>): AgentsShape => ({
  new: unexpected,
  send: unexpected,
  type: unexpected,
  inspect: unexpected,
  close: unexpected,
  ...methods,
})
const inRex = (methods: Partial<AgentsShape>) =>
  Result.succeed<Caller>({ callerId: "block:C", agents: stubAgents(methods) })
const outsideRex = Result.map(detectRuntime({}), () => ({ callerId: "", agents: stubAgents({}) }))

const exchange = (
  caller: Result.Result<Caller, ReturnType<typeof agentError>>,
  request: object,
  protocolVersion = "2025-11-25",
) =>
  Effect.gen(function* () {
    const out: Array<string> = []
    const lines = [
      {
        jsonrpc: "2.0",
        id: 0,
        method: "initialize",
        params: { protocolVersion, capabilities: {}, clientInfo: { name: "test", version: "0" } },
      },
      { jsonrpc: "2.0", method: "notifications/initialized" },
      { jsonrpc: "2.0", id: 1, ...request },
    ]
    const stdio = Stdio.layerTest({
      stdin: Stream.make(lines.map((l) => JSON.stringify(l)).join("\n") + "\n").pipe(Stream.encodeText),
      stdout: () => Sink.forEach((chunk) => Effect.sync(() => out.push(String(chunk)))),
    })
    // Once stdin ends, the server interrupts the fiber that started it, so it gets its own.
    yield* Fiber.await(yield* Effect.forkChild(Layer.launch(mcpServer(caller).pipe(Layer.provide(stdio)))))
    const byId = new Map<unknown, any>()
    for (const line of out
      .join("")
      .split("\n")
      .filter((l) => l !== "")) {
      const msg = JSON.parse(line)
      byId.set(msg.id, msg.result ?? msg)
    }
    return byId
  })

const call = (caller: Result.Result<Caller, ReturnType<typeof agentError>>, name: string, args: unknown) =>
  Effect.map(exchange(caller, { method: "tools/call", params: { name, arguments: args } }), (r) => r.get(1))

const expectWire = (result: any, isError: boolean, payload: object) => {
  expect(result.isError).toBe(isError)
  expect(result.structuredContent).toEqual(payload)
  expect(result.content).toHaveLength(1)
  expect(result.content[0].type).toBe("text")
  expect(JSON.parse(result.content[0].text)).toEqual(payload)
}

describe("initialize and tools/list", () => {
  it.effect("give the instructions and exactly the five tools with their descriptions and object roots", () =>
    Effect.map(exchange(outsideRex, { method: "tools/list" }), (r) => {
      expect(r.get(0).instructions).toBe(
        "Starts CLI agents (claude, codex, pi) in terminal windows, types into them, and reports their lifecycle: idle, working, done, blocked, error, exited, closed. It keeps no records and never reads their output. To be woken on a change, run `lak agent wait <id> --since <since>` in the background; there is no wait tool.",
      )
      const tools: Array<any> = r.get(1).tools
      expect(tools).toHaveLength(5)
      expect(Object.fromEntries(tools.map((t) => [t.name, t.description]))).toEqual({
        agent_new:
          "Start a CLI agent (claude, codex or pi) with a first prompt in a new terminal window. Returns its id and since. To be woken, run `lak agent wait <id> --since <since>` in the background.",
        agent_send:
          "Type a message into an agent's prompt and press Enter. Refused while the agent is blocked, such as at a permission request; to answer that prompt, use agent_type instead. Refused after its CLI has exited. Only one party should type into an agent at a time. Returns since for the next wait.",
        agent_type:
          "Type text into an agent's terminal as is, such as an answer to its prompt. Never presses Enter or checks its state, so the text goes to whatever has focus: read its terminal first. Returns since for the next wait.",
        agent_inspect:
          "Show one agent's current lifecycle state, when it changed, where it runs, and the app and message it reports.",
        agent_close: "Close an agent's terminal, which ends its CLI.",
      })
      for (const t of tools) {
        expect([t.name, t.inputSchema.type, t.outputSchema?.type]).toEqual([t.name, "object", "object"])
      }
    }),
  )

  it.effect.each([
    { offered: "2024-11-05", negotiated: "2025-11-25" },
    { offered: "2025-03-26", negotiated: "2025-11-25" },
    { offered: "2025-06-18", negotiated: "2025-06-18" },
  ])("an offer of $offered negotiates $negotiated and keeps every outputSchema", ({ offered, negotiated }) =>
    Effect.map(exchange(outsideRex, { method: "tools/list" }, offered), (r) => {
      expect(r.get(0).protocolVersion).toBe(negotiated)
      expect(r.get(1).tools.map((t: any) => t.outputSchema?.type)).toEqual([
        "object",
        "object",
        "object",
        "object",
        "object",
      ])
    }),
  )
})

const run = (verb: "wait" | "send" | "close" | "inspect", since?: string | null) =>
  since === undefined
    ? { _tag: "Run" as const, verb, id: "block:B", text: `${verb}?` }
    : { _tag: "Run" as const, verb, id: "block:B", text: `${verb}?`, since }

describe("tools/call inside Rex", () => {
  it.effect("agent_new passes the caller's id and the decoded input, and returns the output with hints", () => {
    const seen: Array<unknown> = []
    const agents = inRex({
      new: (callerId, input) => {
        seen.push(callerId, input)
        return Effect.succeed({ id: "block:B", runtime: RUNTIME, since: SINCE, next: [] })
      },
    })
    return Effect.map(call(agents, "agent_new", { harness: "pi", model: "m", prompt: "hi" }), (result) => {
      expect(seen).toEqual(["block:C", { harness: "pi", model: "m", prompt: "hi" }])
      expectWire(result, false, { id: "block:B", runtime: RUNTIME, since: SINCE, hints: [] })
    })
  })

  it.effect("renders a Run step as its text, then the command alone, and a wait as `lak agent wait`", () => {
    const agents = inRex({
      close: ({ id }) =>
        Effect.succeed({
          id,
          next: [
            { _tag: "Say", text: "Note." },
            run("wait", SINCE),
            run("wait", null),
            run("send"),
            run("close"),
            run("inspect"),
          ],
        }),
    })
    return Effect.map(call(agents, "agent_close", { id: "block:B" }), (result) => {
      expect(result.structuredContent.hints).toEqual([
        "Note.",
        "wait?",
        `lak agent wait block:B --since ${SINCE}`,
        "wait?",
        "lak agent wait block:B",
        "send?",
        'agent_send {"id":"block:B","message":"<text>"}',
        "close?",
        'agent_close {"id":"block:B"}',
        "inspect?",
        'agent_inspect {"id":"block:B"}',
      ])
    })
  })

  it.effect("agent_close on a block the runtime reports gone is an isError NOT_FOUND with no hints", () => {
    const fake = makeFakeRuntime({ close: [{ gone: true }] })
    const harnesses = Layer.succeed(Harnesses, { get: () => assert.fail("unexpected harness lookup") })
    return Effect.gen(function* () {
      const result = yield* call(Result.succeed({ callerId: "block:C", agents: yield* Agents }), "agent_close", {
        id: "block:B",
      })
      expectWire(result, true, {
        code: "NOT_FOUND",
        message: "No agent block:B: its block is closed or the id is wrong.",
        hints: [],
      })
    }).pipe(Effect.provide(Layer.provide(agentsLayer, Layer.merge(fake.layer, harnesses))))
  })

  it.effect("a blocked agent_send points to agent_type, which types the answer as is", () => {
    const blocked = {
      records: [{ state: "blocked", kind: "permission", updated_at: SINCE }],
      child: { pid: 1 },
      last_exit: null,
    }
    const fake = makeFakeRuntime({ locate: [RUNTIME], read: [blocked], typeText: [undefined] })
    const harnesses = Layer.succeed(Harnesses, { get: () => assert.fail("unexpected harness lookup") })
    return Effect.gen(function* () {
      const caller = Result.succeed({ callerId: "block:C", agents: yield* Agents })
      const refused = yield* call(caller, "agent_send", { id: "block:B", message: "hi" })
      expect(refused.isError).toBe(true)
      expect(refused.structuredContent.hints).toContain('agent_type {"id":"block:B","text":"<text>"}')

      const typed = yield* call(caller, "agent_type", { id: "block:B", text: "1" })
      expect(fake.calls.filter((c) => c.method === "typeText").map((c) => c.args)).toEqual([[RUNTIME, "1"]])
      const since = typed.structuredContent.since
      expectWire(typed, false, {
        id: "block:B",
        since,
        hints: [
          "To wait until it finishes its turn or needs input, you can run this in the background:",
          `lak agent wait block:B --since ${since}`,
        ],
      })
    }).pipe(Effect.provide(Layer.provide(agentsLayer, Layer.merge(fake.layer, harnesses))))
  })

  it.effect("an agent error is an isError payload with rendered hints", () => {
    const agents = inRex({
      send: ({ id }) => agentError({ code: "NOT_LIVE", id }, "quit"),
    })
    return Effect.map(call(agents, "agent_send", { id: "block:B", message: "hi" }), (result) => {
      expectWire(result, true, {
        code: "NOT_LIVE",
        message: "quit",
        hints: ["Its CLI has quit. To close the pane, you can run:", 'agent_close {"id":"block:B"}'],
      })
    })
  })

  it.effect.each([
    { name: "agent_send", args: { id: "block:B" } },
    { name: "agent_type", args: { id: "block:B", text: "" } },
    { name: "agent_new", args: { harness: "vim", model: "m", prompt: "hi" } },
    { name: "agent_new", args: { harness: "pi", model: "m", prompt: "hi", label: "-x" } },
    { name: "agent_inspect", args: { id: "" } },
  ])("bad input to $name is an INVALID_ARGUMENT payload, not a JSON-RPC error", ({ name, args }) =>
    Effect.map(call(inRex({}), name, args), (result) => {
      expect(result).toMatchObject({ isError: true, structuredContent: { code: "INVALID_ARGUMENT", hints: [] } })
      expect(JSON.parse(result.content[0].text)).toEqual(result.structuredContent)
    }),
  )
})

describe("tools/call outside Rex", () => {
  it.effect.each([{ args: { id: "block:B" } }, { args: { id: 42 } }])(
    "$args gives RUNTIME_NOT_DETECTED with no hints",
    ({ args }) =>
      Effect.map(call(outsideRex, "agent_inspect", args), (result) => {
        expect(result).toMatchObject({
          isError: true,
          structuredContent: { code: "RUNTIME_NOT_DETECTED", hints: [] },
        })
      }),
  )
})
