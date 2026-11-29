import { spawnSync } from "node:child_process"
import { readFileSync, realpathSync } from "node:fs"
import { homedir } from "node:os"
import { dirname, join } from "node:path"
import { describe, expect, it } from "@effect/vitest"
import { Effect } from "effect"
import { Harnesses, harnessesLayer, makeHarnesses } from "../../../src/agent/Harness.js"
import { claudeHarness } from "../../../src/integrations/claude/agent-harness.js"
import { codexHarness } from "../../../src/integrations/codex/agent-harness.js"
import { piHarness } from "../../../src/integrations/pi/agent-harness.js"

describe("start argv", () => {
  it("claude", () => {
    expect(claudeHarness.start({ model: "opus", prompt: "hi there" })).toMatchInlineSnapshot(`
      [
        "claude",
        "--model",
        "opus",
        "--permission-mode",
        "auto",
        "hi there",
      ]
    `)
  })
  it("codex", () => {
    expect(codexHarness.start({ model: "gpt-5", prompt: "hi there" })).toMatchInlineSnapshot(`
      [
        "codex",
        "--model",
        "gpt-5",
        "--approve-for-me",
        "hi there",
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
  it("no harness passes a session id", () => {
    for (const h of [claudeHarness, codexHarness, piHarness])
      expect(h.start({ model: "m", prompt: "p" })).not.toContain("--session-id")
  })
  it("keeps a dash-leading prompt as one last argv element", () => {
    for (const h of [claudeHarness, codexHarness, piHarness]) {
      const argv = h.start({ model: "m", prompt: "-n --flag  x" })
      expect(argv.at(-1)).toBe("-n --flag  x")
      expect(argv.filter((a) => a === "-n --flag  x")).toHaveLength(1)
    }
  })
  it("pi puts -- before the prompt, and a space before a leading @", () => {
    expect(piHarness.start({ model: "m", prompt: "--help" }).slice(-2)).toEqual(["--", "--help"])
    expect(piHarness.start({ model: "m", prompt: "@notes.txt" }).slice(-2)).toEqual(["--", " @notes.txt"])
  })
})

/** pi's installed `args.js`: the managed install that the `pi` on PATH (else ~/.pi/agent) points at. */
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

describe("pi argv against pi's real parser", () => {
  // Fails, never skips, when pi's parser cannot be loaded: install pi (it must be on PATH or in ~/.pi/agent).
  it("delivers any prompt as the message, never as an option or file", async () => {
    const path = piArgsPath()
    const { parseArgs } = (await import(path)) as { parseArgs: (args: ReadonlyArray<string>) => PiParsed }
    const prompts = ["--help", "-n --flag  x", "@notes.txt", "-p", "--", "@", "a normal prompt"]
    let ran = 0
    for (const prompt of prompts) {
      const parsed = parseArgs(piHarness.start({ model: "p/m", prompt }).slice(1))
      expect(parsed.model, prompt).toBe("p/m")
      expect(parsed.help, prompt).toBeUndefined()
      expect(parsed.version, prompt).toBeUndefined()
      expect(parsed.print, prompt).toBeUndefined()
      expect(parsed.fileArgs, prompt).toEqual([])
      expect(parsed.unknownFlags.size, prompt).toBe(0)
      expect(parsed.diagnostics, prompt).toEqual([])
      expect(parsed.messages, prompt).toHaveLength(1)
      expect(parsed.messages[0]?.trim(), prompt).toBe(prompt.trim())
      ran++
    }
    expect(ran).toBe(prompts.length)
  })
})

describe("Harnesses registry", () => {
  const record = { claude: claudeHarness, codex: codexHarness, pi: piHarness }
  it("get returns the harness by name", () => {
    const reg = makeHarnesses(record)
    expect(reg.get("claude")).toBe(claudeHarness)
    expect(reg.get("codex")).toBe(codexHarness)
    expect(reg.get("pi")).toBe(piHarness)
  })
  it("rejects an entry under the wrong key at type level", () => {
    // @ts-expect-error pi harness under the claude key
    makeHarnesses({ claude: piHarness, codex: codexHarness, pi: piHarness })
  })
  it.effect("harnessesLayer is the one line app/layers.ts writes", () =>
    Effect.gen(function* () {
      const reg = yield* Harnesses
      expect(reg.get("pi")).toBe(piHarness)
    }).pipe(Effect.provide(harnessesLayer(record))),
  )
})
