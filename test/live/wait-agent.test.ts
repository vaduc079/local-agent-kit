// Live check of src/integrations/rex/wait-agent.lua against a real Rex server.
// Creates its own throwaway sessions (and, for the server-kill case, its own server on a temp socket)
// and removes only those. Run: pnpm test:live wait-agent
import { type ChildProcess, spawn } from "node:child_process"
import { existsSync, mkdtempSync } from "node:fs"
import { tmpdir } from "node:os"
import { join, resolve } from "node:path"
import { afterAll, beforeAll, describe, expect, it } from "vitest"
import {
  ABSENT,
  REPORTER,
  rex,
  rexResult,
  removeServerFolder,
  startWatch,
  Throwaway,
  Watch,
  type Target,
} from "../support/rex-live.js"

const SCRIPT = resolve("src/integrations/rex/wait-agent.lua")
const throwaway = new Throwaway()
const watches: Array<Watch> = []
const servers: Array<ChildProcess> = []
const serverAddresses: Array<string> = []

const watch = (target: Target, options: Parameters<typeof startWatch>[2] = {}): Watch => {
  const w = startWatch(target, SCRIPT, options)
  watches.push(w)
  return w
}

const types = (w: Watch): Array<string> => w.json().map((l) => l["type"] as string)

// A keep-open window in the second session, running a shell that reports each line it reads as a status.
const reporter = (session: string) => throwaway.newWindow(session, ["--keep-open"], REPORTER)

describe("wait-agent.lua (live Rex)", () => {
  let second: Target // second throwaway session that holds the watched blocks

  beforeAll(() => {
    second = throwaway.newSession(["sleep", "600"])
  })

  afterAll(() => {
    for (const w of watches) w.kill()
    for (const s of servers) s.kill("SIGKILL")
    for (const address of serverAddresses) removeServerFolder(address)
    throwaway.cleanup()
  })

  it("prints a snapshot, one status line per report, exited, then closed", async () => {
    const target = reporter(second.session)
    const w = watch(target)
    await w.until((l) => l.some((x) => x["type"] === "snapshot"))
    const snapshot = w.json()[0]!
    expect(snapshot).toMatchObject({ type: "snapshot", records: [], last_exit: null })
    expect(snapshot["child"].pid).toBeGreaterThan(0)

    throwaway.say(target, "working")
    await w.until((l) => l.filter((x) => x["type"] === "status").length === 1)
    throwaway.say(target, "done")
    await w.until((l) => l.filter((x) => x["type"] === "status").length === 2)
    const statuses = w.json().filter((l) => l["type"] === "status")
    expect(statuses.map((s) => [s["id"], s["record"].state, s["record"].app])).toEqual([
      ["", "working", "probe"],
      ["", "done", "probe"],
    ])
    expect(Date.parse(statuses[1]!["record"].updated_at)).toBeGreaterThan(Date.parse(statuses[0]!["record"].updated_at))

    // Exit of the block's own command.
    throwaway.say(target, "exit")
    await w.until((l) => l.some((x) => x["type"] === "exited"))
    expect(w.json().find((l) => l["type"] === "exited")).toEqual({ type: "exited", exit_code: 5 })

    // The window is kept open, so closing it is what ends the watch.
    rex("window", "close", "-s", target.session, target.window)
    expect(await w.exitCode()).toBe(0)
    expect(types(w)).toEqual(["snapshot", "status", "status", "exited", "closed"])
  }, 60_000)

  it("a snapshot of an exited block has child null and last_exit", async () => {
    const target = throwaway.newWindow(second.session, ["--keep-open"], ["sh", "-c", "exit 3"])
    await new Promise((r) => setTimeout(r, 1000))
    const w = watch(target)
    await w.until((l) => l.length > 0)
    expect(w.json()[0]).toMatchObject({ type: "snapshot", child: null, last_exit: { exit_code: 3 } })
    w.kill()
    rex("window", "close", "-s", target.session, target.window)
  }, 30_000)

  it("reports a closed block's own close as the last line and exits 0", async () => {
    const target = throwaway.newWindow(second.session, [], ["sleep", "600"])
    const w = watch(target)
    await w.until((l) => l.some((x) => x["type"] === "snapshot"))
    rex("window", "close", "-s", target.session, target.window)
    expect(await w.exitCode()).toBe(0)
    expect(types(w)).toEqual(["snapshot", "closed"])
  }, 30_000)

  it("ends with closed when its session is killed", async () => {
    const doomed = throwaway.newSession(["sleep", "600"])
    const w = watch(doomed)
    await w.until((l) => l.some((x) => x["type"] === "snapshot"))
    rex("session", "kill", doomed.session)
    expect(await w.exitCode()).toBe(0)
    expect(types(w)).toEqual(["snapshot", "closed"])
  }, 30_000)

  it("rex do exits 3 with no output for an absent block, an absent session, and a closed block", async () => {
    const closing = throwaway.newWindow(second.session, [], ["sleep", "600"])
    rex("window", "close", "-s", closing.session, closing.window)
    const cases: Array<Target> = [
      { session: second.session, block: `block:${ABSENT}` },
      { session: `session:${ABSENT}`, block: `block:${ABSENT}` },
      closing,
    ]
    for (const target of cases) {
      const w = watch(target)
      // oxlint-disable-next-line no-await-in-loop
      expect(await w.exitCode()).toBe(3)
      expect(w.lines).toEqual([])
    }
  }, 30_000)

  it("rex do -b without -s exits 3 for a block in another session; with -s it streams", async () => {
    const target = throwaway.newWindow(second.session, [], ["sleep", "600"])
    const unscoped = rexResult([
      "do",
      "-b",
      target.block,
      SCRIPT,
      "--args",
      JSON.stringify({ session: target.session, block: target.block }),
    ])
    expect(unscoped.status).toBe(3)
    expect(unscoped.stdout).toBe("")

    const w = watch(target)
    await w.until((l) => l.some((x) => x["type"] === "snapshot"))
    w.kill()
    rex("window", "close", "-s", target.session, target.window)
  }, 30_000)

  it("--fail-fast: a handler error makes rex do exit non-zero; without it, rex keeps listening", async () => {
    const target = reporter(second.session)
    const code = `
      rex.on("terminal.program_status_changed", function() error("boom") end)
      print("armed")
    `
    const run = (failFast: boolean): Watch => {
      const w = new Watch(
        spawn(
          "rex",
          [
            "--autostart=false",
            "do",
            ...(failFast ? ["--fail-fast"] : []),
            "-s",
            target.session,
            "-b",
            target.block,
            "-e",
            code,
          ],
          {
            stdio: ["ignore", "pipe", "pipe"],
          },
        ),
      )
      watches.push(w)
      return w
    }
    const strict = run(true)
    await strict.until(() => strict.lines.includes("armed"))
    throwaway.say(target, "working")
    expect(await strict.exitCode()).toBe(1)

    const lenient = run(false)
    await lenient.until(() => lenient.lines.includes("armed"))
    throwaway.say(target, "done")
    await new Promise((r) => setTimeout(r, 1500))
    expect(await Promise.race([lenient.exited, Promise.resolve("running")])).toBe("running")
    lenient.kill()
    rex("window", "close", "-s", target.session, target.window)
  }, 30_000)

  it("keeps streaming past the default 10 s --timeout", async () => {
    const target = reporter(second.session)
    const w = watch(target) // no --timeout: Rex's default is 10s
    await w.until((l) => l.some((x) => x["type"] === "snapshot"))
    await new Promise((r) => setTimeout(r, 15_000))
    expect(await Promise.race([w.exited, Promise.resolve("running")])).toBe("running")
    throwaway.say(target, "working")
    await w.until((l) => l.some((x) => x["type"] === "status"))
    expect(w.json().find((l) => l["type"] === "status")!["record"].state).toBe("working")
    w.kill()
    rex("window", "close", "-s", target.session, target.window)
  }, 60_000)

  it("exits non-zero when its Rex server is killed", async () => {
    const dir = mkdtempSync(join(tmpdir(), "lak-rex-"))
    const socket = join(dir, "rex.sock")
    const address = `unix://${socket}`
    serverAddresses.push(address)
    const server = spawn(
      "rex",
      ["server", "run", "--listen", address, "--state-dir", join(dir, "state"), "--restore=false"],
      { stdio: "ignore" },
    )
    servers.push(server)
    for (let i = 0; i < 100 && !(existsSync(socket) && rexResult(["ls"], address).status === 0); i++) {
      // oxlint-disable-next-line no-await-in-loop
      await new Promise((r) => setTimeout(r, 100))
    }
    const target = throwaway.newSession(["sleep", "600"], address)
    const w = watch(target, { server: address })
    await w.until((l) => l.some((x) => x["type"] === "snapshot"))
    server.kill("SIGKILL")
    const code = await w.exitCode(20_000)
    expect(code).not.toBe(0)
    expect(code).not.toBeNull()
    expect(types(w)).toEqual(["snapshot"])
  }, 60_000)
})
