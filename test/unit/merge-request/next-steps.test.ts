import { describe, expect, it } from "@effect/vitest"
import { nextSteps } from "../../../src/merge-request/domain/next-steps.js"

const URL = "https://gitlab.com/group/project/-/merge_requests/42"
const since = "v1.e30"

describe("nextSteps", () => {
  it("a wake hints how to inspect and how to watch again from its cursor", () => {
    expect(nextSteps({ _tag: "Woke", url: URL, since, ended: false })).toEqual([
      { _tag: "Run", verb: "inspect", url: URL, text: expect.any(String) },
      { _tag: "Run", verb: "watch", url: URL, since, text: expect.any(String) },
    ])
  })

  it("a wake after the merge request ended hints how to inspect, not how to wait", () => {
    expect(nextSteps({ _tag: "Woke", url: URL, since, ended: true })).toEqual([
      { _tag: "Say", text: expect.any(String) },
      { _tag: "Run", verb: "inspect", url: URL, text: expect.any(String) },
    ])
  })

  it("a timeout hints how to keep watching from the same cursor", () => {
    expect(nextSteps({ _tag: "TimedOut", url: URL, since })).toEqual([
      { _tag: "Run", verb: "watch", url: URL, since, text: expect.any(String) },
    ])
  })
})
