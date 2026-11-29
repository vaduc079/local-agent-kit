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
}

export interface FakeRex {
  readonly calls: () => ReadonlyArray<{ readonly argv: ReadonlyArray<string>; readonly stdin: string }>
  /** The pid of the call that hung. */
  readonly pid: () => number
}

/**
 * Puts `test/support/fake-rex.mjs` first on `PATH` as `rex`; call N gets `responses[N]`. Undo with
 * `vi.unstubAllEnvs()` (the tests call it in `afterEach`).
 */
export const installFakeRex = (responses: ReadonlyArray<FakeResponse>): FakeRex => {
  const dir = mkdtempSync(join(tmpdir(), "fake-rex-"))
  const source = readFileSync(join(import.meta.dirname, "fake-rex.mjs"), "utf8")
  writeFileSync(join(dir, "rex"), source.replace(/^#!.*/u, `#!${process.execPath}`), { mode: 0o755 })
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
