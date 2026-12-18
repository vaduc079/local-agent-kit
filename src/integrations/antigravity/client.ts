export const startArgv = (input: { model: string; prompt: string }): ReadonlyArray<string> => [
  "agy",
  // Bind values with `=`: agy rejects positional prompts and pre-scans standalone `-h`/`--help`/`--version` tokens.
  `--model=${input.model}`,
  `--prompt-interactive=${input.prompt}`,
]
