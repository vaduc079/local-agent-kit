package domain

type StepKind string

const (
	StepSay StepKind = "Say"
	StepRun StepKind = "Run"
)

type StepVerb string

const (
	VerbInspect StepVerb = "inspect"
	VerbWatch   StepVerb = "watch"
)

type NextStep struct {
	Kind  StepKind
	Verb  StepVerb
	URL   string
	Since string
	Text  string
}

const (
	hintWatchNext   = "To wait for the next change, you can run this in the background:"
	hintInspectNow  = "To see its current state, you can run:"
	hintEnded       = "It is merged or closed, so nothing more will change."
	hintKeepWaiting = "Nothing changed yet. To keep waiting, you can run this in the background:"
)

func InspectSteps(url, since string, ended bool) []NextStep {
	if ended {
		return []NextStep{{Kind: StepSay, Text: hintEnded}}
	}
	return []NextStep{{Kind: StepRun, Verb: VerbWatch, URL: url, Since: since, Text: hintWatchNext}}
}

func WatchWokeSteps(url, since string, ended bool) []NextStep {
	inspect := NextStep{Kind: StepRun, Verb: VerbInspect, URL: url, Text: hintInspectNow}
	if ended {
		return []NextStep{
			{Kind: StepSay, Text: hintEnded},
			inspect,
		}
	}
	return []NextStep{
		inspect,
		{Kind: StepRun, Verb: VerbWatch, URL: url, Since: since, Text: hintWatchNext},
	}
}

func WatchTimedOutSteps(url, since string) []NextStep {
	return []NextStep{{Kind: StepRun, Verb: VerbWatch, URL: url, Since: since, Text: hintKeepWaiting}}
}

// RenderHints renders NextSteps identically for CLI and MCP (MCP has no mr_watch tool).
func RenderHints(steps []NextStep) []string {
	hints := make([]string, 0, len(steps)*2)
	for _, s := range steps {
		switch s.Kind {
		case StepSay:
			hints = append(hints, s.Text)
		case StepRun:
			switch s.Verb {
			case VerbInspect:
				hints = append(hints, s.Text, "lak mr inspect "+s.URL)
			case VerbWatch:
				hints = append(hints, s.Text, "lak mr watch "+s.URL+" --since "+s.Since)
			}
		}
	}
	return hints
}
