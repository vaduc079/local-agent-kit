export const startArgv = (input: {
  readonly model: string
  readonly prompt: string
  readonly effort?: string | undefined
}): ReadonlyArray<string> => [
  "claude",
  "--model",
  input.model,
  ...(input.effort === undefined ? [] : ["--effort", input.effort]),
  "--",
  input.prompt,
]
