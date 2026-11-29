/** Claude Code CLI primitives. Tool terms only; no domain imports. */

export const startArgv = (input: { model: string; prompt: string }): ReadonlyArray<string> => [
  "claude",
  "--model",
  input.model,
  "--permission-mode",
  "auto",
  input.prompt,
]
