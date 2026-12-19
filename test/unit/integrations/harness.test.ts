import { spawnSync } from "node:child_process"
import { existsSync, readFileSync, realpathSync } from "node:fs"
import { homedir } from "node:os"
import { dirname, join } from "node:path"
import { describe, expect, it } from "@effect/vitest"
import { Effect } from "effect"
import { Harnesses, harnessesLayer } from "../../../src/agent/Harness.js"
import { agyHarness } from "../../../src/integrations/antigravity/agent-harness.js"
import { claudeHarness } from "../../../src/integrations/claude/agent-harness.js"
import { codexHarness } from "../../../src/integrations/codex/agent-harness.js"
import { piHarness } from "../../../src/integrations/pi/agent-harness.js"

describe("start argv", () => {
  it("claude puts a dash-leading prompt after --", () => {
    expect(claudeHarness.start({ model: "opus", prompt: "-n --flag  x" })).toMatchInlineSnapshot(`
      [
        "claude",
        "--model",
        "opus",
        "--",
        "-n --flag  x",
      ]
    `)
  })
  it("codex puts a dash-leading prompt after --", () => {
    expect(codexHarness.start({ model: "gpt-5", prompt: "-n --flag  x" })).toMatchInlineSnapshot(`
      [
        "codex",
        "--model",
        "gpt-5",
        "--",
        "-n --flag  x",
      ]
    `)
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
  it("agy binds model and a dash-leading prompt with =", () => {
    expect(agyHarness.start({ model: "gemini-4-hydrogen-low", prompt: "-n --flag  x" })).toMatchInlineSnapshot(`
      [
        "agy",
        "--model=gemini-4-hydrogen-low",
        "--prompt-interactive=-n --flag  x",
      ]
    `)
  })
  it("each harness maps an optional effort level to its CLI flag", () => {
    expect(claudeHarness.start({ model: "opus", effort: "high", prompt: "hi" })).toEqual([
      "claude",
      "--model",
      "opus",
      "--effort",
      "high",
      "--",
      "hi",
    ])
    expect(codexHarness.start({ model: "gpt-5", effort: "xhigh", prompt: "hi" })).toEqual([
      "codex",
      "--model",
      "gpt-5",
      "--config",
      'model_reasoning_effort="xhigh"',
      "--",
      "hi",
    ])
    expect(piHarness.start({ model: "anthropic/claude-opus-5-5", effort: "medium", prompt: "hi" })).toEqual([
      "pi",
      "--model",
      "anthropic/claude-opus-5-5",
      "--thinking",
      "medium",
      "--",
      "hi",
    ])
    expect(agyHarness.start({ model: "gemini-4-neon-high", effort: "low", prompt: "hi" })).toEqual([
      "agy",
      "--model=gemini-4-neon-high",
      "--effort=low",
      "--prompt-interactive=hi",
    ])
  })
})

const piArgsPath = (): string | undefined => {
  const onPath = spawnSync("sh", ["-c", "command -v pi"], { encoding: "utf8" }).stdout.trim()
  const agentDir = onPath === "" ? join(homedir(), ".pi", "agent") : dirname(dirname(realpathSync(onPath)))
  const versionFile = join(agentDir, "install", "current-version")
  if (!existsSync(versionFile)) return undefined
  const version = readFileSync(versionFile, "utf8").trim()
  const path = join(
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
  return existsSync(path) ? path : undefined
}

const piArgs = piArgsPath()

type PiParsed = {
  messages: ReadonlyArray<string>
  fileArgs: ReadonlyArray<string>
  unknownFlags: ReadonlyMap<string, unknown>
  diagnostics: ReadonlyArray<unknown>
  model?: string
  thinking?: string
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

describe.skipIf(piArgs === undefined)("pi argv against pi's real parser", () => {
  it.each(piFixtures)("delivers $name as the one message", async ({ prompt, message }) => {
    const { parseArgs } = (await import(piArgs!)) as { parseArgs: (args: ReadonlyArray<string>) => PiParsed }
    const parsed = parseArgs(piHarness.start({ model: "p/m", effort: "high", prompt }).slice(1))
    expect(parsed.model).toBe("p/m")
    expect(parsed.thinking).toBe("high")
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
  const record = { claude: claudeHarness, codex: codexHarness, pi: piHarness, agy: agyHarness }
  it("rejects an entry under the wrong key at type level", () => {
    // @ts-expect-error pi harness under the claude key
    harnessesLayer({ claude: piHarness, codex: codexHarness, pi: piHarness, agy: agyHarness })
  })
  it.effect("harnessesLayer resolves each harness by name", () =>
    Effect.gen(function* () {
      const reg = yield* Harnesses
      expect(reg.get("claude")).toBe(claudeHarness)
      expect(reg.get("codex")).toBe(codexHarness)
      expect(reg.get("pi")).toBe(piHarness)
      expect(reg.get("agy")).toBe(agyHarness)
    }).pipe(Effect.provide(harnessesLayer(record))),
  )
})
