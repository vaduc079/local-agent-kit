import { type ChildProcess, spawn, spawnSync } from "node:child_process"
import { resolve } from "node:path"
import { afterAll, beforeAll, describe, expect, it } from "vitest"
import { rex, rexResult, Throwaway, type Target } from "../support/rex-live.js"

// These checks start real claude, codex and pi agents and spend model calls, so they run only with
// LAK_LIVE_HARNESS=1. LAK_LIVE_HARNESS_ONLY=claude,pi narrows the harnesses. See test/live/README.md.
// @effect-diagnostics-next-line processEnv:off
const ENABLED = process.env["LAK_LIVE_HARNESS"] === "1"
// @effect-diagnostics-next-line processEnv:off
const ONLY = (process.env["LAK_LIVE_HARNESS_ONLY"] ?? "claude,codex,pi").split(",")

const BIN = resolve("dist/bin.js")
const TURN = "3m"
const TURN_MS = 200_000

type Harness = "claude" | "codex" | "pi"

const HARNESSES: ReadonlyArray<{ harness: Harness; model: string; quit: string }> = [
  { harness: "claude", model: "claude-haiku-5-5", quit: "/exit" },
  { harness: "codex", model: "gpt-6-luna", quit: "/quit" },
  { harness: "pi", model: "anthropic/claude-haiku-5-5", quit: "/quit" },
]

const FIVE = "What is 2 + 3? Reply with only the number as an uppercase English word."
const DASH_START_FAILS: ReadonlySet<Harness> = new Set(["claude", "codex"])

type Out = Record<string, any>

const throwaway = new Throwaway()
const children: Array<ChildProcess> = []
let caller: Target
// Agents run in the repo: Claude Code stops at its folder-trust dialog (`blocked`, kind `permission`) in a new folder.
const cwd = process.cwd()

/** One `lak` call from the throwaway caller pane, as its JSON stdout line (or stderr line on failure). */
const lak = (args: ReadonlyArray<string>, stdin?: string): { code: number | null; out: Out } => {
  const run = spawnSync("node", [BIN, ...args], {
    cwd,
    encoding: "utf8",
    env: { ...process.env, REX_BLOCK: caller.block },
    ...(stdin === undefined ? {} : { input: stdin }),
  })
  const line = (run.stdout.trim() || run.stderr.trim()).split("\n").at(-1) ?? "{}"
  console.log(`lak ${args[1] ?? args[0]} → ${line}`)
  return { code: run.status, out: JSON.parse(line) as Out }
}

/** A background `lak agent wait`, as a caller runs it; resolves with its exit code and JSON line. */
const startWait = (id: string, since: string | null, timeout: string): Promise<{ code: number | null; out: Out }> => {
  const started = performance.now()
  const child = spawn(
    "node",
    [BIN, "agent", "wait", id, ...(since === null ? [] : ["--since", since]), "--timeout", timeout],
    { cwd, env: { ...process.env, REX_BLOCK: caller.block }, stdio: ["ignore", "pipe", "pipe"] },
  )
  children.push(child)
  let stdout = ""
  let stderr = ""
  child.stdout.setEncoding("utf8").on("data", (c: string) => (stdout += c))
  child.stderr.setEncoding("utf8").on("data", (c: string) => (stderr += c))
  return new Promise((done) =>
    child.on("close", (code) => {
      const line = (stdout.trim() || stderr.trim()).split("\n").at(-1) ?? "{}"
      console.log(`lak wait (${Math.round(performance.now() - started)} ms) → ${line}`)
      done({ code, out: JSON.parse(line) as Out })
    }),
  )
}

const screen = (id: string): string => rex("capture", "-s", id, "-b", id)

const inspectState = (id: string): string => lak(["agent", "inspect", id]).out["state"] as string

const until = async (what: string, check: () => boolean, ms = 60_000): Promise<void> => {
  for (let waited = 0; waited < ms; waited += 500) {
    if (check()) return
    // oxlint-disable-next-line no-await-in-loop
    await new Promise((r) => setTimeout(r, 500))
  }
  throw new Error(`timed out after ${ms} ms waiting for ${what}`)
}

/**
 * Waits for the turn that `since` starts, then checks no second wake follows within 15 s. pi reports `done`
 * twice about a second apart (technical-design §4 edge 3), so for pi one more `done` within 3 s is allowed.
 */
const turnEndsOnce = async (harness: Harness, id: string, since: string): Promise<void> => {
  const woke = await startWait(id, since, TURN)
  expect(woke.code).toBe(0)
  expect(woke.out).toMatchObject({ status: "woke", reason: "done" })
  let again = await startWait(id, woke.out["since"] as string, "15s")
  const gap = Date.parse(again.out["state_at"] as string) - Date.parse(woke.out["state_at"] as string)
  if (harness === "pi" && again.out["status"] === "woke" && again.out["reason"] === "done" && gap < 3_000) {
    console.log(`pi reported done again ${gap} ms later`)
    again = await startWait(id, again.out["since"] as string, "15s")
  }
  expect(again.code).toBe(3)
  expect(again.out).toMatchObject({ status: "timed_out", reason: null })
}

describe.skipIf(!ENABLED)("harness checks (live Rex, real CLIs)", () => {
  beforeAll(() => {
    caller = throwaway.newSession(["sleep", "3600"])
  })

  afterAll(() => {
    for (const child of children) child.kill("SIGTERM")
    throwaway.cleanup()
  })

  describe.each(HARNESSES.filter((h) => ONLY.includes(h.harness)))("$harness", ({ harness, model, quit }) => {
    let id: string

    it(
      "stays quiet on startup idle and wakes once on done",
      async () => {
        const started = lak(["agent", "new", "--harness", harness, "--model", model, "--", FIVE])
        expect(started.code).toBe(0)
        id = started.out["id"] as string
        // Codex ending its turn with `idle` would read as `aborted` here, not `done` (§6 assumption).
        await turnEndsOnce(harness, id, started.out["since"] as string)
        expect(screen(id)).toContain("FIVE")
      },
      TURN_MS + 30_000,
    )

    // claude and codex parse a dash-leading positional as an option and exit (1 and 2), because lak puts
    // no `--` before the prompt (§6 assumption failed; README). `it.fails` flips once lak adds the `--`.
    ;(DASH_START_FAILS.has(harness) ? it.fails : it)(
      "takes a dash-leading start prompt as the prompt",
      async () => {
        const started = lak([
          "agent",
          "new",
          "--harness",
          harness,
          "--model",
          model,
          "--",
          `--flag-like start: ${FIVE}`,
        ])
        const dashed = started.out["id"] as string
        try {
          const woke = await startWait(dashed, started.out["since"] as string, TURN)
          expect(woke.out).toMatchObject({ status: "woke", reason: "done" })
          expect(screen(dashed)).toContain("FIVE")
        } finally {
          lak(["agent", "close", dashed])
        }
      },
      TURN_MS + 30_000,
    )

    it(
      "submits a multi-line send as one message",
      async () => {
        const sent = lak(["agent", "send", id], "The code word is zebra.\nReply with only the code word, in uppercase.")
        expect(sent.code).toBe(0)
        await turnEndsOnce(harness, id, sent.out["since"] as string)
        expect(screen(id)).toContain("ZEBRA")
      },
      TURN_MS + 30_000,
    )

    it(
      "submits a dash-leading send as one message",
      async () => {
        const sent = lak([
          "agent",
          "send",
          id,
          "--",
          "--version? No: what is 3 + 4? Reply with only the uppercase word.",
        ])
        expect(sent.code).toBe(0)
        await turnEndsOnce(harness, id, sent.out["since"] as string)
        expect(screen(id)).toContain("SEVEN")
      },
      TURN_MS + 30_000,
    )

    it.runIf(harness === "pi")(
      "wakes aborted on Esc during a turn",
      async () => {
        const sent = lak([
          "agent",
          "send",
          id,
          "--",
          "Write the English words for every number from 1 to 1000, one per line. No tools.",
        ])
        // The wait must be watching before Esc: an abort before its first snapshot is not seen (README).
        const woke = startWait(id, sent.out["since"] as string, TURN)
        await until("working", () => inspectState(id) === "working")
        await new Promise((r) => setTimeout(r, 1_000))
        rex("send-key", "-s", id, "-b", id, "escape")
        const { out } = await woke
        expect(out).toMatchObject({ status: "woke", reason: "aborted", state: "idle" })
      },
      TURN_MS,
    )

    it("wakes exited with the exit code when the CLI quits, then closed after close", async () => {
      const since = lak(["agent", "inspect", id]).out["state_at"] as string
      // The quit command goes in like any message: `send` types it and presses Enter.
      expect(lak(["agent", "send", id, "--", quit]).code).toBe(0)
      const exited = await startWait(id, since, "1m")
      expect(exited.out).toMatchObject({ status: "woke", reason: "exited", state: "exited" })
      expect(typeof exited.out["exit_code"]).toBe("number")
      expect(lak(["agent", "close", id]).code).toBe(0)
      const closed = await startWait(id, null, "30s")
      expect(closed.out).toMatchObject({ status: "woke", reason: "closed", state: "closed" })
      expect(rexResult(["block", "inspect", "-s", id, id]).status).toBe(3)
    }, 120_000)
  })
})
