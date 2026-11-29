/** pi CLI primitives. Tool terms only; no domain imports. */

/**
 * pi's parser (dist/cli/args.js) ends options at `--` and takes what follows as messages,
 * except an arg starting with `@`, which it reads as a file reference. It does not trim messages,
 * so a leading space makes `@x` a plain message.
 */
const promptArgs = (prompt: string): ReadonlyArray<string> => ["--", prompt.startsWith("@") ? ` ${prompt}` : prompt]

export const startArgv = (input: { model: string; prompt: string }): ReadonlyArray<string> => [
  "pi",
  "--model",
  input.model,
  ...promptArgs(input.prompt),
]
