import { Context, Effect, Schema } from "effect"
import { McpSchema } from "effect/ai"
import type { ErrorPayload } from "./error-payload.js"

const callResult = (isError: boolean, payload: object) =>
  new McpSchema.CallToolResult({
    isError,
    structuredContent: payload,
    content: [{ type: "text", text: JSON.stringify(payload) }],
  })

// MCP needs a `type: "object"` root; the union of output and error payload is a bare `anyOf` without it.
const jsonSchema = (schema: Schema.Top) => ({ ...Schema.toJsonSchemaDocument(schema).schema, type: "object" as const })

export const tool = (spec: {
  readonly name: string
  readonly description: string
  readonly input: Schema.Top
  readonly output: Schema.Top
  readonly error: Schema.Top
  readonly handle: (args: unknown) => Effect.Effect<object, ErrorPayload>
}) => ({
  tool: new McpSchema.Tool({
    name: spec.name,
    description: spec.description,
    inputSchema: jsonSchema(spec.input),
    outputSchema: jsonSchema(Schema.Union([spec.output, spec.error])),
  }),
  annotations: Context.empty(),
  handle: (args: unknown) =>
    spec.handle(args).pipe(
      Effect.match({
        onFailure: (payload) => callResult(true, payload),
        onSuccess: (payload) => callResult(false, payload),
      }),
    ),
})
