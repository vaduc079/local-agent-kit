package domain

import (
	"slices"
	"strconv"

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

// BaselineOf captures the baseline state of a merge/pull request snapshot so a subsequent watch
// reports only what changes after it.
func BaselineOf(mr MrSnapshot, notesThrough *NotesThrough) Baseline {
	var ci *BaselineCI
	if mr.CI != nil && IsFinalStatus(mr.CI.Status) {
		var fin *string
		if mr.CI.FinishedAt != nil {
			s := *mr.CI.FinishedAt
			fin = &s
		}
		ci = &BaselineCI{
			Key:        resolvedCIKey(mr),
			Status:     FinalStatus(mr.CI.Status),
			FinishedAt: fin,
		}
	}
	return Baseline{
		Head:               mr.Head,
		CI:                 ci,
		Verdict:            Decide(mr).Verdict,
		Draft:              mr.Draft,
		ChangesRequestedBy: sortedUnique(mr.Reviews.ChangesRequestedBy),
		NotesThrough:       advanceNotesThrough(notesThrough, mr.Notes),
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

	reported := baseline.CI
	if pushed {
		reported = nil
	}
	ci := mr.CI
	ciFinished := ci != nil && IsFinalStatus(ci.Status) && isNewFinish(reported, resolvedCIKey(mr), ci)
	if ciFinished {
		failed := ci.Failed
		if failed == nil {
			failed = []FailedCheck{}
		}
		var pipeDetail *PipelineDetail
		if ci.Pipeline != nil {
			p := *ci.Pipeline
			if p.Downstream == nil {
				p.Downstream = []Downstream{}
			}
			pipeDetail = &p
		}
		var checksDetail *ChecksDetail
		if ci.Checks != nil {
			c := *ci.Checks
			checksDetail = &c
		}
		changes = append(changes, CIFinishedChange{
			Kind:     "ci_finished",
			Status:   FinalStatus(ci.Status),
			Failed:   failed,
			Pipeline: pipeDetail,
			Checks:   checksDetail,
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

	// Only wake on changes_requested_by transitions; approved_by changes without a verdict flip stay silent.
	prevReq := sortedUnique(baseline.ChangesRequestedBy)
	if !slices.Equal(current.ChangesRequestedBy, prevReq) {
		changes = append(changes, ChangesRequestedChange{
			Kind: "changes_requested",
			By:   current.ChangesRequestedBy,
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

	// Not kept in the baseline: a watch on an ended merge/pull request returns at once instead of
	// waiting for news that cannot come.
	if mr.State == StateMerged || mr.State == StateClosed {
		changes = append(changes, EndedChange{
			Kind:  "ended",
			State: mr.State,
		})
	}

	fillsTime := reported != nil && reported.FinishedAt == nil &&
		current.CI != nil && current.CI.FinishedAt != nil
	nextCI := reported
	if ciFinished || fillsTime {
		nextCI = current.CI
	}
	current.CI = nextCI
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

// A retry of the same CI run can finish in the same status between two reads; only its finish
// time tells. Without both times, the same key and status is the same result, and a known time
// later fills in the missing one so the next retry is news.
func isNewFinish(reported *BaselineCI, key string, ci *CI) bool {
	if reported == nil || reported.Key != key || string(reported.Status) != ci.Status {
		return true
	}
	if reported.FinishedAt == nil || ci.FinishedAt == nil {
		return false
	}
	return mustMicros(*ci.FinishedAt) > mustMicros(*reported.FinishedAt)
}

func resolvedCIKey(mr MrSnapshot) string {
	if mr.CIKey != "" {
		return mr.CIKey
	}
	if mr.CI != nil && mr.CI.Pipeline != nil {
		return strconv.FormatInt(mr.CI.Pipeline.ID, 10)
	}
	return ""
}

func sortedUnique(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	cp := make([]string, len(in))
	copy(cp, in)
	slices.Sort(cp)
	return slices.Compact(cp)
}
