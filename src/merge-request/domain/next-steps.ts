export type NextStep =
  | { readonly _tag: "Run"; readonly verb: "inspect"; readonly url: string; readonly text: string }
  | {
      readonly _tag: "Run"
      readonly verb: "watch"
      readonly url: string
      readonly since: string
      readonly text: string
    }
  | { readonly _tag: "Say"; readonly text: string }

/** An output with `next` in place of `hints`; each entry point renders `next` its own way. Distributes over unions. */
export type WithNext<A extends { readonly hints: unknown }> = A extends unknown
  ? Omit<A, "hints"> & { readonly next: ReadonlyArray<NextStep> }
  : never

/** `ended`: the merge request is merged or closed, so nothing more is worth waiting for. */
type Outcome =
  | { readonly _tag: "Inspect"; readonly url: string; readonly since: string; readonly ended: boolean }
  | { readonly _tag: "Woke"; readonly url: string; readonly since: string; readonly ended: boolean }
  | { readonly _tag: "TimedOut"; readonly url: string; readonly since: string }

const HINTS = {
  watchNext: "To wait for the next change, you can run this in the background:",
  inspectNow: "To see its current state, you can run:",
  ended: "It is merged or closed, so nothing more will change.",
  keepWaiting: "Nothing changed yet. To keep waiting, you can run this in the background:",
}

export const nextSteps = (o: Outcome): ReadonlyArray<NextStep> => {
  const watch = (text: string): NextStep => ({ _tag: "Run", verb: "watch", url: o.url, since: o.since, text })
  switch (o._tag) {
    case "Inspect":
      return o.ended ? [{ _tag: "Say", text: HINTS.ended }] : [watch(HINTS.watchNext)]
    case "Woke": {
      const inspect: NextStep = { _tag: "Run", verb: "inspect", url: o.url, text: HINTS.inspectNow }
      return o.ended ? [{ _tag: "Say", text: HINTS.ended }, inspect] : [inspect, watch(HINTS.watchNext)]
    }
    case "TimedOut":
      return [watch(HINTS.keepWaiting)]
  }
}
