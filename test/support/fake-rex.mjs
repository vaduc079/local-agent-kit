#!/usr/bin/env node
// Stand-in for `rex`: appends {argv, stdin} to $FAKE_REX_DIR/calls.jsonl, then replays call N's entry of
// $FAKE_REX_RESPONSES (a JSON array; the last entry repeats). `hang` records its pid in
// $FAKE_REX_DIR/pid before printing, then keeps the process open. `signal` kills the process with that
// signal once stdout is flushed.
import { appendFileSync, existsSync, readFileSync, writeFileSync } from "node:fs"

const dir = process.env.FAKE_REX_DIR
const log = `${dir}/calls.jsonl`
const argv = process.argv.slice(2)
const callIndex = existsSync(log) ? readFileSync(log, "utf8").split("\n").filter(Boolean).length : 0
appendFileSync(log, `${JSON.stringify({ argv, stdin: readFileSync(0, "utf8") })}\n`)

const responses = JSON.parse(process.env.FAKE_REX_RESPONSES ?? "[]")
const response = responses[Math.min(callIndex, responses.length - 1)] ?? {}
if (response.hang) writeFileSync(`${dir}/pid`, String(process.pid))
const count = response.window && Number(new RegExp(response.window.match, "u").exec(argv.join(" "))?.[1] ?? 0)
const stdout = response.window
  ? response.stdout.replace('"$WINDOW"', JSON.stringify(response.window.nodes.slice(0, count)))
  : (response.stdout ?? "")
process.stderr.write(response.stderr ?? "")
process.stdout.write(stdout, () => {
  if (response.signal) process.kill(process.pid, response.signal)
})
if (response.hang) {
  setInterval(() => {}, 1000)
} else {
  process.exitCode = response.exit ?? 0
}
