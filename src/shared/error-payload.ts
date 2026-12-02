import { Schema } from "effect"

export const errorPayload = <const Code extends string>(codes: ReadonlyArray<Code>) =>
  Schema.Struct({ code: Schema.Literals(codes), message: Schema.String, hints: Schema.Array(Schema.String) })

export type ErrorPayload = ReturnType<typeof errorPayload<string>>["Type"]
