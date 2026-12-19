import { NodeServices } from "@effect/platform-node"
import { assert, describe, expect, it } from "@effect/vitest"
import { Effect, Fiber, Layer, Result, Schema, SchemaRepresentation, Sink, Stream } from "effect"
import * as Stdio from "effect/Stdio"
import { Agents, agentsLayer, type AgentsShape } from "../../../src/agent/Agents.js"
import { agentError } from "../../../src/agent/domain/errors.js"
import type { Caller } from "../../../src/agent/mcp.js"
import type { Verb } from "../../../src/agent/domain/next-steps.js"
import { detectRuntime } from "../../../src/app/layers.js"
import { rootCommand } from "../../../src/app/root-command.js"
import { Harnesses } from "../../../src/agent/Harness.js"
import { mcpServer } from "../../../src/mcp/server.js"
import { MrError } from "../../../src/merge-request/domain/errors.js"
import type { MrSnapshot } from "../../../src/merge-request/domain/model.js"
import type { MergeRequests } from "../../../src/merge-request/MergeRequests.js"
import { runCli } from "../../../src/shared/cli.js"
import { makeFakeForge } from "../../support/fake-forge.js"
import { makeFakeRuntime } from "../../support/fake-runtime.js"

const RUNTIME = { name: "rex", session: "session:S", window: "window:W", block: "block:B" } as const
const SINCE = "2026-11-28T01:15:02.120000Z"

const unexpected = () => Effect.die("unexpected call")
const stubAgents = (methods: Partial<AgentsShape>): AgentsShape => ({
  new: unexpected,
  send: unexpected,
  inspect: unexpected,
  close: unexpected,
  ...methods,
})
const inRex = (methods: Partial<AgentsShape>) =>
  Result.succeed<Caller>({ callerId: "block:C", agents: stubAgents(methods) })
const outsideRex = Result.map(detectRuntime({}), () => ({ callerId: "", agents: stubAgents({}) }))

const launch = (caller: Result.Result<Caller, ReturnType<typeof agentError>>, mr = makeFakeForge([]).layer) =>
  Layer.launch(mcpServer(caller).pipe(Layer.provide(mr)))

/** Sends `requests` with ids 1, 2, ... after the handshake (id 0) and returns each result by id. */
const exchange = <E, R>(
  serve: Effect.Effect<unknown, E, R>,
  requests: ReadonlyArray<object>,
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
      ...requests.map((request, i) => ({ jsonrpc: "2.0", id: i + 1, ...request })),
    ]
    const stdio = Stdio.layerTest({
      stdin: Stream.make(lines.map((l) => JSON.stringify(l)).join("\n") + "\n").pipe(Stream.encodeText),
      stdout: () => Sink.forEach((chunk) => Effect.sync(() => out.push(String(chunk)))),
    })
    // Once stdin ends, the server interrupts the fiber that started it, so it gets its own.
    yield* Fiber.await(yield* Effect.forkChild(serve.pipe(Effect.provide(stdio))))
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

const toolCall = (name: string, args: unknown) => ({ method: "tools/call", params: { name, arguments: args } })

const call = (
  caller: Result.Result<Caller, ReturnType<typeof agentError>>,
  name: string,
  args: unknown,
  mr?: Layer.Layer<MergeRequests>,
) => Effect.map(exchange(launch(caller, mr), [toolCall(name, args)]), (r) => r.get(1))

const expectWire = (result: any, isError: boolean, payload: object) => {
  expect(result.isError).toBe(isError)
  expect(result.structuredContent).toEqual(payload)
  expect(result.content).toHaveLength(1)
  expect(result.content[0].type).toBe("text")
  expect(JSON.parse(result.content[0].text)).toEqual(payload)
}

describe("initialize and tools/list", () => {
  it.effect("give the instructions and exactly the six tools with their descriptions and object roots", () =>
    Effect.map(exchange(launch(outsideRex), [{ method: "tools/list" }]), (r) => {
      const instructions: string = r.get(0).instructions
      const waitSentence =
        /To\s+be\s+woken\s+on\s+a\s+change,\s+run\s+`lak\s+agent\s+wait\s+<id>\s+--since\s+<since>`\s+in\s+the\s+background/u
      const waitAt = instructions.search(waitSentence)
      expect(waitAt).toBeGreaterThanOrEqual(0)
      expect(waitAt).toBeLessThan(250)
      expect(instructions.replace(/\s+/gu, " ")).toMatch(/mr_inspect[^.]*`lak mr watch` is CLI only[^.]*background/u)
      const tools: Array<any> = r.get(1).tools
      expect(tools).toHaveLength(5)
      expect(Object.fromEntries(tools.map((t) => [t.name, t.description]))).toEqual({
        agent_new:
          "Start a CLI agent with a first prompt in a new terminal window. Returns its id and since. To be woken, run `lak agent wait <id> --since <since>` in the background.",
        agent_send:
          "Type text into an agent's terminal. With submit: true, send a message: the text is pasted and Enter pressed as one input, refused while the agent is blocked, such as at a permission request, or after its CLI has exited. Without submit, the text is typed as is with no Enter and no state check, such as an answer to its prompt, so it goes to whatever has focus: read its terminal first. Only one party should type into an agent at a time. Returns since for the next wait.",
        agent_inspect:
          "Show one agent's current lifecycle state, when it changed, where it runs, and the app and message it reports.",
        agent_close: "Close an agent's terminal, which ends its CLI.",
        mr_inspect:
          "Show a GitLab merge request's state, head, pipeline, approvals, unresolved threads and merge verdict now. Returns since for `lak mr watch`.",
      })
      const mrInspect = tools.find((t) => t.name === "mr_inspect")
      expect(mrInspect.inputSchema).toMatchObject({ type: "object", required: ["url"] })
      expect(Object.keys(mrInspect.inputSchema.properties)).toEqual(["url"])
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
    Effect.map(exchange(launch(outsideRex), [{ method: "tools/list" }], offered), (r) => {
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

const run = (verb: Verb, since?: string | null) =>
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
    return Effect.map(
      call(agents, "agent_new", { harness: "pi", model: "m", effort: "high", prompt: "hi" }),
      (result) => {
        expect(seen).toEqual(["block:C", { harness: "pi", model: "m", effort: "high", prompt: "hi" }])
        expectWire(result, false, { id: "block:B", runtime: RUNTIME, since: SINCE, hints: [] })
      },
    )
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
            run("submit"),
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
        'agent_send {"id":"block:B","text":"<text>"}',
        "submit?",
        'agent_send {"id":"block:B","text":"<text>","submit":true}',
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

  it.effect("a blocked agent_send with submit points to agent_send without it, which types the answer as is", () => {
    const blocked = {
      records: [{ state: "blocked", kind: "permission", updated_at: SINCE }],
      child: { pid: 1 },
      last_exit: null,
    }
    const fake = makeFakeRuntime({ locate: [RUNTIME], read: [blocked], typeText: [undefined] })
    const harnesses = Layer.succeed(Harnesses, { get: () => assert.fail("unexpected harness lookup") })
    return Effect.gen(function* () {
      const caller = Result.succeed({ callerId: "block:C", agents: yield* Agents })
      const refused = yield* call(caller, "agent_send", { id: "block:B", text: "hi", submit: true })
      expect(refused.isError).toBe(true)
      expect(refused.structuredContent.hints).toContain('agent_send {"id":"block:B","text":"<text>"}')

      const typed = yield* call(caller, "agent_send", { id: "block:B", text: "1" })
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
    return Effect.map(call(agents, "agent_send", { id: "block:B", text: "hi", submit: true }), (result) => {
      expectWire(result, true, {
        code: "NOT_LIVE",
        message: "quit",
        hints: ["Its CLI has quit. To close the pane, you can run:", 'agent_close {"id":"block:B"}'],
      })
    })
  })

  it.effect.each([
    { name: "agent_send", args: { id: "block:B" } },
    { name: "agent_send", args: { id: "block:B", text: "" } },
    { name: "agent_send", args: { id: "block:B", text: "hi", submit: "yes" } },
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

const MR_URL = "https://gitlab.com/group/project/-/merge_requests/42"
const SNAPSHOT: MrSnapshot = {
  username: "me",
  state: "opened",
  draft: false,
  head: "a1b2c3d4e5f6",
  detailed_merge_status: "mergeable",
  conflicts: false,
  pipeline: {
    id: 7,
    status: "success",
    url: "https://gitlab.com/group/project/-/pipelines/7",
    finished_at: "2026-12-03T03:00:00Z",
    failed_jobs: [],
    downstream: [],
  },
  project_has_pipelines: true,
  approvals: { approved: true, approvals_left: 0, approved_by: ["someone"] },
  unresolved_threads: [{ author: "someone", path: "src/a.ts", body: "Why?", url: `${MR_URL}#note_1` }],
  notes: [],
}

describe("mr_inspect with no runtime detected", () => {
  it.effect("reads the merge request and renders the watch hint as the CLI command", () => {
    const fake = makeFakeForge([SNAPSHOT])
    return Effect.map(call(outsideRex, "mr_inspect", { url: MR_URL }, fake.layer), (result) => {
      expect(fake.calls.map((c) => c.ref.url)).toEqual([MR_URL])
      const since = result.structuredContent.since
      expectWire(result, false, {
        url: MR_URL,
        state: "opened",
        draft: false,
        head: "a1b2c3d4e5f6",
        merge: { verdict: "UNRESOLVED_THREADS", reason: expect.any(String) },
        pipeline: SNAPSHOT.pipeline,
        approvals: SNAPSHOT.approvals,
        unresolved_threads: [
          { author: "someone", by_you: false, path: "src/a.ts", snippet: "Why?", url: `${MR_URL}#note_1` },
        ],
        since,
        hints: [
          "To wait for the next change, you can run this in the background:",
          `lak mr watch ${MR_URL} --since ${since}`,
        ],
      })
    })
  })

  it.effect("a merge request the forge cannot find is an isError NOT_FOUND with no hints", () =>
    Effect.map(
      call(
        outsideRex,
        "mr_inspect",
        { url: MR_URL },
        makeFakeForge([new MrError({ code: "NOT_FOUND", message: "no such merge request" })]).layer,
      ),
      (result) => expectWire(result, true, { code: "NOT_FOUND", message: "no such merge request", hints: [] }),
    ),
  )

  it.effect("a malformed URL is an isError INVALID_ARGUMENT and reads nothing", () => {
    const fake = makeFakeForge([SNAPSHOT])
    return Effect.map(call(outsideRex, "mr_inspect", { url: "https://example.com/x" }, fake.layer), (result) => {
      expect(result).toMatchObject({ isError: true, structuredContent: { code: "INVALID_ARGUMENT", hints: [] } })
      expect(fake.calls).toEqual([])
    })
  })

  it.effect("a merged merge request gives only the message hint, with no watch command", () =>
    Effect.map(
      call(outsideRex, "mr_inspect", { url: MR_URL }, makeFakeForge([{ ...SNAPSHOT, state: "merged" }]).layer),
      (result) => {
        expect(result.isError).toBe(false)
        expect(result.structuredContent.hints).toEqual(["It is merged or closed, so nothing more will change."])
      },
    ),
  )
})

describe("every advertised outputSchema", () => {
  const RUNTIME_ID = { id: "block:B", runtime: RUNTIME }
  const SUCCESS: Record<string, object> = {
    agent_new: { ...RUNTIME_ID, since: SINCE, hints: [] },
    agent_send: { id: "block:B", since: SINCE, hints: ["h"] },
    agent_inspect: { ...RUNTIME_ID, state: "idle", state_at: SINCE, hints: [] },
    agent_close: { id: "block:B", hints: [] },
    mr_inspect: {
      url: MR_URL,
      state: "opened",
      draft: false,
      head: "a1b2c3d4e5f6",
      merge: { verdict: "READY", reason: "r" },
      pipeline: null,
      approvals: SNAPSHOT.approvals,
      unresolved_threads: [],
      since: "v1.e30",
      hints: [],
    },
  }

  it.effect("accepts the tool's success payload and an error payload, and rejects neither-shaped input", () =>
    Effect.map(exchange(launch(outsideRex), [{ method: "tools/list" }]), (r) => {
      const tools: Array<any> = r.get(1).tools
      expect(tools.map((t) => t.name).toSorted()).toEqual(Object.keys(SUCCESS).toSorted())
      for (const t of tools) {
        const { $defs, ...schema } = t.outputSchema
        const accepts = Schema.is(
          SchemaRepresentation.fromJsonSchemaDocument(
            { dialect: "draft-2020-12", schema, definitions: $defs ?? {} },
            { patterns: "apply" },
          ),
        )
        expect([t.name, accepts(SUCCESS[t.name])]).toEqual([t.name, true])
        expect([t.name, accepts({ code: "NOT_FOUND", message: "m", hints: ["h"] })]).toEqual([t.name, true])
        expect([t.name, accepts({ hints: [] })]).toEqual([t.name, false])
      }
    }),
  )
})

describe("lak mcp with no runtime detected", () => {
  it.effect("serves mr_inspect and answers agent tools with RUNTIME_NOT_DETECTED", () => {
    const fake = makeFakeForge([SNAPSHOT])
    const serve = runCli(
      rootCommand(Result.fail(agentError({ code: "RUNTIME_NOT_DETECTED" }, "no runtime")), {}, fake.layer),
      ["mcp"],
    )
    return exchange(serve, [
      toolCall("mr_inspect", { url: MR_URL }),
      toolCall("agent_inspect", { id: "block:B" }),
    ]).pipe(
      Effect.map((r) => {
        expect(r.get(1)).toMatchObject({ isError: false, structuredContent: { url: MR_URL, head: SNAPSHOT.head } })
        expect(fake.calls.map((c) => c.ref.url)).toEqual([MR_URL])
        expect(r.get(2)).toMatchObject({ isError: true, structuredContent: { code: "RUNTIME_NOT_DETECTED" } })
      }),
      // The stdio fake inside `exchange` takes precedence over the real stdio here.
      Effect.provide(NodeServices.layer),
    )
  })
})
