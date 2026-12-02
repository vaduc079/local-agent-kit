type InspectStep = { readonly _tag: "Run"; readonly verb: "inspect"; readonly url: string; readonly text: string }
type WatchStep = {
  readonly _tag: "Run"
  readonly verb: "watch"
  readonly url: string
  readonly since: string
  readonly text: string
}
type SayStep = { readonly _tag: "Say"; readonly text: string }
export type NextStep = InspectStep | WatchStep | SayStep
/** What `inspectSteps` emits: an inspect step only follows a watch. */
export type InspectNextStep = WatchStep | SayStep

/** An output with `next` in place of `hints`; each entry point renders `next` its own way. Distributes over unions. */
export type WithNext<A extends { readonly hints: unknown }, S extends NextStep = NextStep> = A extends unknown
  ? Omit<A, "hints"> & { readonly next: ReadonlyArray<S> }
  : never

/** `ended`: the merge request is merged or closed, so nothing more is worth waiting for. */
type Outcome =
  | { readonly _tag: "Woke"; readonly url: string; readonly since: string; readonly ended: boolean }
  | { readonly _tag: "TimedOut"; readonly url: string; readonly since: string }

const HINTS = {
  watchNext: "To wait for the next change, you can run this in the background:",
  inspectNow: "To see its current state, you can run:",
  ended: "It is merged or closed, so nothing more will change.",
  keepWaiting: "Nothing changed yet. To keep waiting, you can run this in the background:",
}

export const inspectSteps = (o: {
  readonly url: string
  readonly since: string
  readonly ended: boolean
}): ReadonlyArray<InspectNextStep> =>
  o.ended
    ? [{ _tag: "Say", text: HINTS.ended }]
    : [{ _tag: "Run", verb: "watch", url: o.url, since: o.since, text: HINTS.watchNext }]

export const nextSteps = (o: Outcome): ReadonlyArray<NextStep> => {
  const watch = (text: string): NextStep => ({ _tag: "Run", verb: "watch", url: o.url, since: o.since, text })
  switch (o._tag) {
    case "Woke": {
      const inspect: NextStep = { _tag: "Run", verb: "inspect", url: o.url, text: HINTS.inspectNow }
      return o.ended ? [{ _tag: "Say", text: HINTS.ended }, inspect] : [inspect, watch(HINTS.watchNext)]
    }
    case "TimedOut":
      return [watch(HINTS.keepWaiting)]
  }
}
