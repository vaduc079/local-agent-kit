export const startArgv = (input: { model: string; prompt: string }): ReadonlyArray<string> => [
  "codex",
  "--model",
  input.model,
  "--approve-for-me",
  "--",
  input.prompt,
]
