import type { NamedHarness } from "../../agent/Harness.js"
import * as client from "./client.js"

export const claudeHarness: NamedHarness<"claude"> = {
  name: "claude",
  start: client.startArgv,
}
