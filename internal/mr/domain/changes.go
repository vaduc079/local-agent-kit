package domain

import (
	"slices"

	"github.com/vaduc079/local-agent-kit/internal/shared"
)

const snippetChars = 120

// Snippet returns the first 120 runes of body without splitting multi-byte UTF-8 sequences.
func Snippet(body string) string {
	count := 0
	for i := range body {
		if count == snippetChars {
			return body[:i]
		}
		count++
	}
	return body
}

// BaselineOf captures the baseline state of a merge request snapshot so a subsequent watch
// reports only what changes after it.
func BaselineOf(mr MrSnapshot, notesThrough *NotesThrough) Baseline {
	var pipeline *BaselinePipeline
	if mr.Pipeline != nil && IsFinalStatus(mr.Pipeline.Status) {
		var fin *string
		if mr.Pipeline.FinishedAt != nil {
			s := *mr.Pipeline.FinishedAt
			fin = &s
		}
		pipeline = &BaselinePipeline{
			ID:         mr.Pipeline.ID,
			Status:     FinalStatus(mr.Pipeline.Status),
			FinishedAt: fin,
		}
	}
	return Baseline{
		Head:         mr.Head,
		Pipeline:     pipeline,
		Verdict:      Decide(mr).Verdict,
		Draft:        mr.Draft,
		NotesThrough: advanceNotesThrough(notesThrough, mr.Notes),
	}
}

// DetectChanges compares a snapshot against a prior baseline and returns ordered changes plus
// the next baseline.
func DetectChanges(baseline Baseline, mr MrSnapshot) ([]Change, Baseline) {
	current := BaselineOf(mr, baseline.NotesThrough)
	changes := []Change{}

	pushed := mr.Head != baseline.Head
	if pushed {
		changes = append(changes, PushedChange{
			Kind: "pushed",
			From: baseline.Head,
			To:   mr.Head,
		})
	}

	reported := baseline.Pipeline
	if pushed {
		reported = nil
	}
	pipeline := mr.Pipeline
	pipelineFinished := pipeline != nil && IsFinalStatus(pipeline.Status) && isNewFinish(reported, pipeline)
	if pipelineFinished {
		failedJobs := pipeline.FailedJobs
		if failedJobs == nil {
			failedJobs = []Job{}
		}
		downstream := pipeline.Downstream
		if downstream == nil {
			downstream = []Downstream{}
		}
		changes = append(changes, PipelineFinishedChange{
			Kind:       "pipeline_finished",
			Status:     FinalStatus(pipeline.Status),
			FailedJobs: failedJobs,
			Downstream: downstream,
		})
	}

	var comments []Comment
	for _, note := range mr.Notes {
		if isAfter(note, baseline.NotesThrough) {
			comments = append(comments, Comment{
				Author:  note.Author,
				ByYou:   note.Author == mr.Username,
				Path:    note.Path,
				Thread:  note.Thread,
				Snippet: Snippet(note.Body),
				URL:     note.URL,
			})
		}
	}
	if len(comments) > 0 {
		changes = append(changes, CommentsChange{
			Kind:     "comments",
			Comments: comments,
		})
	}

	// A move into WAITING is kept in the baseline but not reported: it settles on its own,
	// and the verdict it settles on is the news.
	mv := Decide(mr)
	if mv.Verdict != baseline.Verdict && mv.Verdict != VerdictWaiting {
		changes = append(changes, VerdictChange{
			Kind:   "verdict",
			From:   baseline.Verdict,
			To:     mv.Verdict,
			Reason: mv.Reason,
		})
	}

	// Leaving draft can keep the verdict (NOT_MERGEABLE while approval is pending),
	// and the forge logs it as a system note.
	if mr.Draft != baseline.Draft {
		changes = append(changes, DraftChange{
			Kind:  "draft",
			Draft: mr.Draft,
		})
	}

	// Not kept in the baseline: a watch on an ended merge request returns at once instead of
	// waiting for news that cannot come.
	if mr.State == StateMerged || mr.State == StateClosed {
		changes = append(changes, EndedChange{
			Kind:  "ended",
			State: mr.State,
		})
	}

	fillsTime := reported != nil && reported.FinishedAt == nil &&
		current.Pipeline != nil && current.Pipeline.FinishedAt != nil
	nextPipeline := reported
	if pipelineFinished || fillsTime {
		nextPipeline = current.Pipeline
	}
	current.Pipeline = nextPipeline
	return changes, current
}

// MrSnapshot and Cursor validate every note and cursor time at the boundary.
func mustMicros(at string) int64 {
	us, err := shared.ParseTimestamp(at)
	if err != nil {
		panic("domain: invalid timestamp in validated snapshot/cursor: " + err.Error())
	}
	return us
}

// Resolving a thread sets its note's edit time to the resolve time; only a real edit makes
// the note news again.
func noteTime(note Note) string {
	if note.EditedAt != nil && (note.ResolvedAt == nil || mustMicros(*note.EditedAt) != mustMicros(*note.ResolvedAt)) {
		return *note.EditedAt
	}
	return note.CreatedAt
}

// Forge times may share a second, so the ids at the newest time tell those notes apart.
func isAfter(note Note, through *NotesThrough) bool {
	if through == nil {
		return true
	}
	at := mustMicros(noteTime(note))
	tat := mustMicros(through.At)
	return at > tat || (at == tat && !slices.Contains(through.IDs, note.ID))
}

func advanceNotesThrough(through *NotesThrough, notes []Note) *NotesThrough {
	var acc *NotesThrough
	if through != nil {
		ids := make([]string, len(through.IDs))
		copy(ids, through.IDs)
		acc = &NotesThrough{At: through.At, IDs: ids}
	}
	for _, note := range notes {
		atStr := noteTime(note)
		at := mustMicros(atStr)
		if acc == nil || at > mustMicros(acc.At) {
			acc = &NotesThrough{At: atStr, IDs: []string{note.ID}}
			continue
		}
		if at == mustMicros(acc.At) && !slices.Contains(acc.IDs, note.ID) {
			acc.IDs = append(acc.IDs, note.ID)
		}
	}
	return acc
}

// A retry of the same pipeline can finish in the same status between two reads; only its finish
// time tells. Without both times, the same id and status is the same result, and a known time
// later fills in the missing one so the next retry is news.
func isNewFinish(reported *BaselinePipeline, pipeline *Pipeline) bool {
	if reported == nil || reported.ID != pipeline.ID || string(reported.Status) != pipeline.Status {
		return true
	}
	if reported.FinishedAt == nil || pipeline.FinishedAt == nil {
		return false
	}
	return mustMicros(*pipeline.FinishedAt) > mustMicros(*reported.FinishedAt)
}
