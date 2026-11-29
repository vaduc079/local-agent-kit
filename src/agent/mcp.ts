import { Context, Effect, Layer, type Result, Schema } from "effect"
import { McpSchema, McpServer } from "effect/ai"
import type { AgentsShape, WithNext } from "./Agents.js"
import { agentError, type AgentError, ErrorPayload } from "./domain/errors.js"
import {
  CloseInput,
  CloseOutput,
  InspectInput,
  InspectOutput,
  NewInput,
  NewOutput,
  SendInput,
  SendOutput,
} from "./domain/model.js"
import type { NextStep } from "./domain/next-steps.js"

/** What every tool call needs once a runtime is detected. */
export interface Caller {
  /** The caller's own id (`detectRuntime`); `agent_new` opens its window in the caller's session. */
  readonly callerId: string
  readonly agents: AgentsShape
}

const command = (step: Extract<NextStep, { _tag: "Run" }>): string => {
  switch (step.verb) {
    // MCP has no wait tool, so a wait step renders as the CLI command.
    case "wait":
      return `lak agent wait ${step.id}${step.since == null ? "" : ` --since ${step.since}`}`
    case "send":
      return `agent_send ${JSON.stringify({ id: step.id, message: "<text>" })}`
    case "close":
    case "inspect":
      return `agent_${step.verb} ${JSON.stringify({ id: step.id })}`
  }
}

/** MCP hint renderer: a Say step is its text; a Run step is its text, then the command alone. */
export const renderHint = (step: NextStep): ReadonlyArray<string> =>
  step._tag === "Say" ? [step.text] : [step.text, command(step)]

const callResult = (isError: boolean, payload: object) =>
  new McpSchema.CallToolResult({
    isError,
    structuredContent: payload,
    content: [{ type: "text", text: JSON.stringify(payload) }],
  })

// MCP needs a `type: "object"` root; the union of output and error payload is a bare `anyOf` without it.
const jsonSchema = (schema: Schema.Top) => ({ ...Schema.toJsonSchemaDocument(schema).schema, type: "object" as const })

const tool =
  <I extends Schema.Top, O extends Schema.Top & { readonly Type: { readonly hints: unknown } }>(
    name: string,
    description: string,
    input: I & Schema.Decoder<I["Type"]>,
    output: O,
    run: (caller: Caller, input: I["Type"]) => Effect.Effect<WithNext<O["Type"]>, AgentError>,
  ) =>
  (caller: Result.Result<Caller, AgentError>) => ({
    tool: new McpSchema.Tool({
      name,
      description,
      inputSchema: jsonSchema(input),
      outputSchema: jsonSchema(Schema.Union([output, ErrorPayload])),
    }),
    annotations: Context.empty(),
    // Detection comes before decoding, so outside a runtime bad input also gets RUNTIME_NOT_DETECTED.
    handle: (args: unknown) =>
      Effect.fromResult(caller).pipe(
        Effect.flatMap((c) =>
          Schema.decodeUnknownEffect(input)(args).pipe(
            Effect.mapError((e) => agentError({ code: "INVALID_ARGUMENT" }, e.message)),
            Effect.flatMap((decoded) => run(c, decoded)),
          ),
        ),
        Effect.match({
          onFailure: (e) => callResult(true, e.payload(renderHint)),
          onSuccess: ({ next, ...out }) => callResult(false, { ...out, hints: next.flatMap(renderHint) }),
        }),
      ),
  })

const TOOLS = [
  tool(
    "agent_new",
    "Start a CLI agent (claude, codex or pi) with a first prompt in a new Rex window in your session. Returns its id and since. To be woken, run `lak agent wait <id> --since <since>` in the background.",
    NewInput,
    NewOutput,
    (c, input) => c.agents.new(c.callerId, input),
  ),
  tool(
    "agent_send",
    "Type a message into an agent's prompt and press Enter. Refused while it is blocked, because the text would answer its prompt, and after its CLI exited. Only one party should type into an agent at a time. Returns since for the next wait.",
    SendInput,
    SendOutput,
    (c, input) => c.agents.send(input),
  ),
  tool(
    "agent_inspect",
    "Show one agent's current lifecycle state, when it changed, where it runs in Rex, and the app and message it reports.",
    InspectInput,
    InspectOutput,
    (c, input) => c.agents.inspect(input),
  ),
  tool(
    "agent_close",
    "Close an agent's Rex pane, which ends its CLI. Closing a missing pane succeeds.",
    CloseInput,
    CloseOutput,
    (c, input) => c.agents.close(input),
  ),
]

/** Registers the four `agent_*` tools. A failed detection makes every call return that error. */
export const agentTools = (caller: Result.Result<Caller, AgentError>): Layer.Layer<never, never, McpServer.McpServer> =>
  Layer.effectDiscard(
    Effect.gen(function* () {
      const server = yield* McpServer.McpServer
      yield* Effect.forEach(TOOLS, (make) => server.addTool(make(caller)), { discard: true })
    }),
  )
