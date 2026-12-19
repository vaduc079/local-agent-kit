export const startArgv = (input: {
  readonly model: string
  readonly prompt: string
  readonly effort?: string | undefined
}): ReadonlyArray<string> => [
  "agy",
  // Bind values with `=`: agy rejects positional prompts and pre-scans standalone `-h`/`--help`/`--version` tokens.
  `--model=${input.model}`,
  ...(input.effort === undefined ? [] : [`--effort=${input.effort}`]),
  `--prompt-interactive=${input.prompt}`,
]
