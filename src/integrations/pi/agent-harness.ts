import type { NamedHarness } from "../../agent/Harness.js"
import * as client from "./client.js"

export const piHarness: NamedHarness<"pi"> = {
  name: "pi",
  start: client.startArgv,
}
