export type NextStep =
  | {
      readonly _tag: "Run"
      readonly verb: "watch"
      readonly url: string
      readonly since: string
      readonly text: string
    }
  | { readonly _tag: "Say"; readonly text: string }

type Outcome = { readonly _tag: "Inspect"; readonly url: string; readonly since: string }

const HINTS = {
  watchNext: "To wait for the next change, you can run this in the background:",
}

export const nextSteps = (o: Outcome): ReadonlyArray<NextStep> => {
  switch (o._tag) {
    case "Inspect":
      return [{ _tag: "Run", verb: "watch", url: o.url, since: o.since, text: HINTS.watchNext }]
  }
}
