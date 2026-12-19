export const startArgv = (input: {
  readonly model: string
  readonly prompt: string
  readonly effort?: string | undefined
}): ReadonlyArray<string> => [
  "codex",
  "--model",
  input.model,
  // Codex parses `--config key=value` values as TOML, so quote the effort string.
  ...(input.effort === undefined ? [] : ["--config", `model_reasoning_effort=${JSON.stringify(input.effort)}`]),
  "--",
  input.prompt,
]
