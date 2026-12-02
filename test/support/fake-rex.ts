import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { vi } from "vitest"

export interface FakeResponse {
  readonly stdout?: string
  readonly stderr?: string
  readonly exit?: number
  /** Print, then stay open until killed. */
  readonly hang?: boolean
  readonly signal?: NodeJS.Signals
  /** Replaces `"$WINDOW"` in `stdout` with the first N `nodes`, N being what `match` captures from the argv. */
  readonly window?: { readonly match: string; readonly nodes: ReadonlyArray<unknown> }
}

export interface FakeRex {
  readonly calls: () => ReadonlyArray<{ readonly argv: ReadonlyArray<string>; readonly stdin: string }>
  readonly pid: () => number
}

/**
 * Puts `test/support/fake-rex.mjs` first on `PATH` as `name`; call N gets `responses[N]`.
 * Undo with `vi.unstubAllEnvs()`.
 */
export const installFakeRex = (responses: ReadonlyArray<FakeResponse>, name = "rex"): FakeRex => {
  const dir = mkdtempSync(join(tmpdir(), "fake-rex-"))
  const source = readFileSync(join(import.meta.dirname, "fake-rex.mjs"), "utf8")
  writeFileSync(join(dir, name), source.replace(/^#!.*/u, `#!${process.execPath}`), { mode: 0o755 })
  vi.stubEnv("PATH", `${dir}:/usr/bin:/bin`)
  vi.stubEnv("FAKE_REX_DIR", dir)
  vi.stubEnv("FAKE_REX_RESPONSES", JSON.stringify(responses))
  return {
    calls: () =>
      existsSync(join(dir, "calls.jsonl"))
        ? readFileSync(join(dir, "calls.jsonl"), "utf8")
            .split("\n")
            .filter((l) => l !== "")
            .map((l) => JSON.parse(l) as { argv: Array<string>; stdin: string })
        : [],
    pid: () => Number(readFileSync(join(dir, "pid"), "utf8")),
  }
}
