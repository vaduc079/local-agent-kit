import { spawnSync } from "node:child_process"
import { readFileSync, realpathSync } from "node:fs"
import { homedir } from "node:os"
import { dirname, join } from "node:path"
import { describe, expect, it } from "@effect/vitest"
import { Effect } from "effect"
import { Harnesses, harnessesLayer } from "../../../src/agent/Harness.js"
import { claudeHarness } from "../../../src/integrations/claude/agent-harness.js"
import { codexHarness } from "../../../src/integrations/codex/agent-harness.js"
import { piHarness } from "../../../src/integrations/pi/agent-harness.js"

describe("start argv", () => {
  it("claude", () => {
    expect(claudeHarness.start({ model: "opus", prompt: "-n --flag  x" })).toMatchInlineSnapshot(`
      [
        "claude",
        "--model",
        "opus",
        "--permission-mode",
        "auto",
        "--",
        "-n --flag  x",
      ]
    `)
  })
  it("codex", () => {
    expect(codexHarness.start({ model: "gpt-5", prompt: "-n --flag  x" })).toMatchInlineSnapshot(`
      [
        "codex",
        "--model",
        "gpt-5",
        "--approve-for-me",
        "--",
        "-n --flag  x",
      ]
    `)
  })
  it.each([
    ["claude", claudeHarness],
    ["codex", codexHarness],
  ] as const)("%s puts a dash-leading prompt after -- as the last argument", (_, harness) => {
    const argv = harness.start({ model: "m", prompt: "-say pong" })
    expect(argv.slice(-2)).toEqual(["--", "-say pong"])
    expect(argv.indexOf("--")).toBe(argv.lastIndexOf("--"))
  })
  it("pi passes provider/model through", () => {
    expect(piHarness.start({ model: "anthropic/claude-opus-5-5", prompt: "hi" })).toMatchInlineSnapshot(`
      [
        "pi",
        "--model",
        "anthropic/claude-opus-5-5",
        "--",
        "hi",
      ]
    `)
  })
})

const piArgsPath = (): string => {
  const onPath = spawnSync("sh", ["-c", "command -v pi"], { encoding: "utf8" }).stdout.trim()
  const agentDir = onPath === "" ? join(homedir(), ".pi", "agent") : dirname(dirname(realpathSync(onPath)))
  const version = readFileSync(join(agentDir, "install", "current-version"), "utf8").trim()
  return join(
    agentDir,
    "install",
    "releases",
    version,
    "node_modules",
    "@earendil-works",
    "pi-coding-agent",
    "dist",
    "cli",
    "args.js",
  )
}

type PiParsed = {
  messages: ReadonlyArray<string>
  fileArgs: ReadonlyArray<string>
  unknownFlags: ReadonlyMap<string, unknown>
  diagnostics: ReadonlyArray<unknown>
  model?: string
  help?: boolean
  version?: boolean
  print?: boolean
}

const piFixtures: ReadonlyArray<{ name: string; prompt: string; message: string }> = [
  { name: "long flag", prompt: "--help", message: "--help" },
  { name: "dash-leading with double space", prompt: "-n --flag  x", message: "-n --flag  x" },
  { name: "file reference", prompt: "@notes.txt", message: " @notes.txt" },
  { name: "short flag", prompt: "-p", message: "-p" },
  { name: "separator", prompt: "--", message: "--" },
  { name: "lone @", prompt: "@", message: " @" },
  { name: "boundary whitespace", prompt: "  padded  ", message: "  padded  " },
  { name: "ordinary prompt", prompt: "a normal prompt", message: "a normal prompt" },
]

describe("pi argv against pi's real parser", () => {
  it.each(piFixtures)("delivers $name as the one message", async ({ prompt, message }) => {
    const { parseArgs } = (await import(piArgsPath())) as { parseArgs: (args: ReadonlyArray<string>) => PiParsed }
    const parsed = parseArgs(piHarness.start({ model: "p/m", prompt }).slice(1))
    expect(parsed.model).toBe("p/m")
    expect(parsed.help).toBeUndefined()
    expect(parsed.version).toBeUndefined()
    expect(parsed.print).toBeUndefined()
    expect(parsed.fileArgs).toEqual([])
    expect(parsed.unknownFlags.size).toBe(0)
    expect(parsed.diagnostics).toEqual([])
    expect(parsed.messages).toEqual([message])
  })
})

describe("Harnesses registry", () => {
  const record = { claude: claudeHarness, codex: codexHarness, pi: piHarness }
  it("rejects an entry under the wrong key at type level", () => {
    // @ts-expect-error pi harness under the claude key
    harnessesLayer({ claude: piHarness, codex: codexHarness, pi: piHarness })
  })
  it.effect("harnessesLayer resolves each harness by name", () =>
    Effect.gen(function* () {
      const reg = yield* Harnesses
      expect(reg.get("claude")).toBe(claudeHarness)
      expect(reg.get("codex")).toBe(codexHarness)
      expect(reg.get("pi")).toBe(piHarness)
    }).pipe(Effect.provide(harnessesLayer(record))),
  )
})
