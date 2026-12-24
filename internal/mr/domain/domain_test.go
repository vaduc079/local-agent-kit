package domain

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

const testURL = "https://gitlab.com/group/project/-/merge_requests/42"

func strPtr(s string) *string                { return &s }
func boolPtr(b bool) *bool                   { return &b }
func threadPtr(s ThreadStatus) *ThreadStatus { return &s }

func TestParseMrRef(t *testing.T) {
	valid := []struct {
		raw     string
		forge   ForgeKind
		project string
		iid     int64
	}{
		{
			raw:     "https://gitlab.com/group/project/-/merge_requests/42",
			forge:   ForgeGitLab,
			project: "group/project",
			iid:     42,
		},
		{
			raw:     "https://gitlab.com/group/sub.1/proj_2-name/-/merge_requests/9999999999",
			forge:   ForgeGitLab,
			project: "group/sub.1/proj_2-name",
			iid:     9999999999,
		},
		{
			raw:     "https://gitlab.com/a/b/c/d/-/merge_requests/1",
			forge:   ForgeGitLab,
			project: "a/b/c/d",
			iid:     1,
		},
		{
			raw:     "https://github.com/octocat/hello-world/pull/42",
			forge:   ForgeGitHub,
			project: "octocat/hello-world",
			iid:     42,
		},
		{
			raw:     "https://github.com/org_1/repo.name-2/pull/9999999999",
			forge:   ForgeGitHub,
			project: "org_1/repo.name-2",
			iid:     9999999999,
		},
		{
			raw:     "https://github.com/wei/pull/pull/42",
			forge:   ForgeGitHub,
			project: "wei/pull",
			iid:     42,
		},
		{
			raw:     "https://github.com/pull/pull/pull/1",
			forge:   ForgeGitHub,
			project: "pull/pull",
			iid:     1,
		},
	}
	for _, tc := range valid {
		ref, err := ParseMrRef(tc.raw)
		if err != nil {
			t.Fatalf("ParseMrRef(%q) unexpected error: %v", tc.raw, err)
		}
		if ref.Forge != tc.forge || ref.URL != tc.raw || ref.Project != tc.project || ref.IID != tc.iid {
			t.Fatalf("ParseMrRef(%q) = %+v, want forge=%s project=%q iid=%d", tc.raw, ref, tc.forge, tc.project, tc.iid)
		}
	}

	invalid := []string{
		"",
		"http://gitlab.com/group/project/-/merge_requests/42",
		"http://github.com/owner/repo/pull/42",
		"https://example.com/group/project/-/merge_requests/42",
		"https://gitlab.com/project/-/merge_requests/42",
		"https://gitlab.com/group/project/-/merge_requests/0",
		"https://gitlab.com/group/project/-/merge_requests/01",
		"https://gitlab.com/group/project/-/merge_requests/-1",
		"https://gitlab.com/group/project/-/merge_requests/10000000000", // 11 digits
		"https://gitlab.com/group/project/-/merge_requests/42/diffs",
		"https://gitlab.com/group/project/-/merge_requests/42?view=inline",
		"https://gitlab.com/group/project/-/merge_requests/42#note_1",
		"https://gitlab.com/group/../project/-/merge_requests/42",
		"https://gitlab.com/group/./project/-/merge_requests/42",
		"https://gitlab.com/./project/-/merge_requests/42",
		"https://gitlab.com/../project/-/merge_requests/42",
		"https://gitlab.com/group/..//-/merge_requests/42",
		"https://gitlab.com/group/..-/merge_requests/42",
		"https://gitlab.com/group/.. /-/merge_requests/42",
		"https://gitlab.com/group/../../-/merge_requests/42",
		"https://gitlab.com/group/..//project/-/merge_requests/42",
		"https://gitlab.com/group/..project/../-/merge_requests/42",
		"https://gitlab.com/group/project%20name/-/merge_requests/42",
		"https://gitlab.com/group/projéct/-/merge_requests/42",
		"https://github.com/onlyowner/pull/42",
		"https://github.com/a/b/c/pull/42",
		"https://github.com/owner/repo/issues/42",
		"https://github.com/owner/repo/pull/0",
		"https://github.com/owner/repo/pull/01",
		"https://github.com/owner/repo/pull/10000000000",
		"https://github.com/owner/repo/pull/42/files",
		"https://github.com/owner/repo/pull/42?w=1",
		"https://github.com/owner/repo/pull/42#issuecomment-1",
		"https://github.com/owner/../pull/42",
		"https://github.com/./repo/pull/42",
		"https://github.com/owner/repo/-/merge_requests/42",
		"https://gitlab.com/owner/repo/pull/42",
	}
	for _, raw := range invalid {
		_, err := ParseMrRef(raw)
		if err == nil {
			t.Fatalf("ParseMrRef(%q) expected error, got nil", raw)
		}
		mrErr, ok := err.(*MrError)
		if !ok || mrErr.Code != ErrInvalidArgument {
			t.Fatalf("ParseMrRef(%q) err = %#v, want INVALID_ARGUMENT", raw, err)
		}
	}
}

func readySnapshot() MrSnapshot {
	return MrSnapshot{
		Forge:               ForgeGitLab,
		Username:            "me",
		State:               StateOpen,
		Draft:               false,
		Head:                "abc123",
		DetailedMergeStatus: "mergeable",
		Conflicts:           false,
		CI: &CI{
			Status:     "success",
			URL:        "https://gitlab.com/p/1",
			FinishedAt: strPtr("2026-12-03T03:00:00Z"),
			Failed:     []FailedCheck{},
			Pipeline: &PipelineDetail{
				ID:         1,
				Downstream: []Downstream{},
			},
		},
		CIKey:             "1",
		ProjectHasCI:      true,
		Reviews:           Reviews{Approved: true, ApprovalsLeft: 0, ApprovedBy: []string{"someone"}, ChangesRequestedBy: []string{}},
		UnresolvedThreads: []UnresolvedThread{},
		Notes:             []Note{},
	}
}

func TestDecide(t *testing.T) {
	withPipelineStatus := func(status string) *CI {
		c := *readySnapshot().CI
		p := *c.Pipeline
		c.Status = status
		c.Pipeline = &p
		return &c
	}
	makeThreads := func(n int) []UnresolvedThread {
		out := make([]UnresolvedThread, n)
		for i := range n {
			out[i] = UnresolvedThread{Author: "someone", Body: "why?", URL: "#note"}
		}
		return out
	}

	if mv := Decide(readySnapshot()); mv.Verdict != VerdictReady || mv.Reason != "mergeable; pipeline 1 success" {
		t.Fatalf("got %+v", mv)
	}
	skipped := readySnapshot()
	skipped.CI = withPipelineStatus("skipped")
	if mv := Decide(skipped); mv.Verdict != VerdictReady || mv.Reason != "mergeable; pipeline 1 skipped" {
		t.Fatalf("got %+v", mv)
	}

	noCI := readySnapshot()
	noCI.CI = nil
	noCI.ProjectHasCI = false
	if mv := Decide(noCI); mv.Verdict != VerdictReady || mv.Reason != "mergeable; project has no CI" {
		t.Fatalf("got %+v", mv)
	}

	noCIYet := readySnapshot()
	noCIYet.CI = nil
	if mv := Decide(noCIYet); mv.Verdict != VerdictWaiting || mv.Reason != "no CI for the head commit yet" {
		t.Fatalf("got %+v", mv)
	}

	cases := []struct {
		name   string
		mutate func(*MrSnapshot)
		want   MergeVerdict
	}{
		{
			name:   "merged",
			mutate: func(s *MrSnapshot) { s.State = StateMerged },
			want:   MergeVerdict{VerdictMergedOrClosed, "merged"},
		},
		{
			name:   "closed outranks conflicts",
			mutate: func(s *MrSnapshot) { s.State = StateClosed; s.Conflicts = true },
			want:   MergeVerdict{VerdictMergedOrClosed, "closed"},
		},
		{
			name:   "locked",
			mutate: func(s *MrSnapshot) { s.State = StateLocked },
			want:   MergeVerdict{VerdictMergedOrClosed, "locked"},
		},
		{
			name:   "conflicts outranks CI",
			mutate: func(s *MrSnapshot) { s.Conflicts = true; s.CI = withPipelineStatus("running") },
			want:   MergeVerdict{VerdictConflicts, "merge conflicts with the target branch"},
		},
		{
			name:   "conflict merge status",
			mutate: func(s *MrSnapshot) { s.DetailedMergeStatus = "conflict" },
			want:   MergeVerdict{VerdictConflicts, "merge conflicts with the target branch"},
		},
		{
			name:   "pipeline failed outranks threads",
			mutate: func(s *MrSnapshot) { s.UnresolvedThreads = makeThreads(1); s.CI = withPipelineStatus("failed") },
			want:   MergeVerdict{VerdictCIFailed, "pipeline 1 failed"},
		},
		{
			name:   "pipeline canceled",
			mutate: func(s *MrSnapshot) { s.CI = withPipelineStatus("canceled") },
			want:   MergeVerdict{VerdictCIFailed, "pipeline 1 canceled"},
		},
		{
			name:   "pipeline manual outranks threads",
			mutate: func(s *MrSnapshot) { s.UnresolvedThreads = makeThreads(1); s.CI = withPipelineStatus("manual") },
			want:   MergeVerdict{VerdictNotMergeable, "pipeline 1 waits on a manual job"},
		},
		{
			name:   "pipeline running outranks threads",
			mutate: func(s *MrSnapshot) { s.UnresolvedThreads = makeThreads(1); s.CI = withPipelineStatus("running") },
			want:   MergeVerdict{VerdictWaiting, "pipeline 1 running"},
		},
		{
			name:   "unresolved threads outrank draft",
			mutate: func(s *MrSnapshot) { s.UnresolvedThreads = makeThreads(2); s.Draft = true },
			want: MergeVerdict{
				VerdictUnresolvedThreads,
				"2 unresolved thread(s); expected while review is open, the next review resolves them",
			},
		},
		{
			name:   "draft outranks pending status",
			mutate: func(s *MrSnapshot) { s.Draft = true; s.DetailedMergeStatus = "checking" },
			want:   MergeVerdict{VerdictNotMergeable, "draft"},
		},
		{
			name:   "not_approved",
			mutate: func(s *MrSnapshot) { s.DetailedMergeStatus = "not_approved" },
			want:   MergeVerdict{VerdictNotMergeable, "approval required"},
		},
		{
			name: "changes_requested with reviewers",
			mutate: func(s *MrSnapshot) {
				s.DetailedMergeStatus = "changes_requested"
				s.Reviews.ChangesRequestedBy = []string{"carol", "dave"}
			},
			want: MergeVerdict{VerdictNotMergeable, "changes requested by carol, dave"},
		},
		{
			name:   "behind maps to branch behind target",
			mutate: func(s *MrSnapshot) { s.DetailedMergeStatus = "behind" },
			want:   MergeVerdict{VerdictNotMergeable, "branch is behind target branch"},
		},
		{
			name:   "need_rebase maps to branch behind target",
			mutate: func(s *MrSnapshot) { s.DetailedMergeStatus = "need_rebase" },
			want:   MergeVerdict{VerdictNotMergeable, "branch is behind target branch"},
		},
		{
			name: "missing required checks",
			mutate: func(s *MrSnapshot) {
				s.DetailedMergeStatus = "missing_checks"
				s.MissingChecks = []string{"build (linux)", "build (macos)"}
			},
			want: MergeVerdict{VerdictNotMergeable, "missing required checks: build (linux), build (macos)"},
		},
		{
			name:   "blocked_status",
			mutate: func(s *MrSnapshot) { s.DetailedMergeStatus = "blocked_status" },
			want:   MergeVerdict{VerdictNotMergeable, "merge status blocked_status"},
		},
		{
			name: "github required check failed wording",
			mutate: func(s *MrSnapshot) {
				s.CI = &CI{
					Status: "failed",
					URL:    "https://github.com/o/r/pull/1/checks",
					Failed: []FailedCheck{
						{Name: "unit", URL: "https://example.com/1", Required: boolPtr(true)},
						{Name: "codecov", URL: "https://example.com/2", Required: boolPtr(false)},
					},
					Checks: &ChecksDetail{Total: 3, Passed: 1, Failed: 2, Pending: 0},
				}
			},
			want: MergeVerdict{VerdictCIFailed, "1 required check(s) failed: unit"},
		},
		{
			name: "github optional check failed while required passed is READY",
			mutate: func(s *MrSnapshot) {
				s.CI = &CI{
					Status: "success",
					URL:    "https://github.com/o/r/pull/1/checks",
					Failed: []FailedCheck{
						{Name: "codecov", URL: "https://example.com/2", Required: boolPtr(false)},
					},
					Checks: &ChecksDetail{Total: 3, Passed: 2, Failed: 1, Pending: 0},
				}
			},
			want: MergeVerdict{VerdictReady, "mergeable; checks passed (1 optional failed)"},
		},
		{
			name: "github manual check wording",
			mutate: func(s *MrSnapshot) {
				s.CI = &CI{
					Status: "manual",
					URL:    "https://github.com/o/r/pull/1/checks",
					Failed: []FailedCheck{},
					Checks: &ChecksDetail{Total: 1, Pending: 1},
				}
			},
			want: MergeVerdict{VerdictNotMergeable, "checks wait on manual approval"},
		},
		{
			name: "github pending checks wording",
			mutate: func(s *MrSnapshot) {
				s.CI = &CI{
					Status: "running",
					URL:    "https://github.com/o/r/pull/1/checks",
					Failed: []FailedCheck{},
					Checks: &ChecksDetail{Total: 3, Passed: 1, Pending: 2},
				}
			},
			want: MergeVerdict{VerdictWaiting, "2 check(s) pending"},
		},
		{
			name: "github canceled checks wording",
			mutate: func(s *MrSnapshot) {
				s.CI = &CI{
					Status: "canceled",
					URL:    "https://github.com/o/r/pull/1/checks",
					Failed: []FailedCheck{},
					Checks: &ChecksDetail{Total: 1, Failed: 1},
				}
			},
			want: MergeVerdict{VerdictCIFailed, "checks canceled"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := readySnapshot()
			tc.mutate(&s)
			got := Decide(s)
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}

	for _, pending := range []string{"unchecked", "checking", "preparing", "approvals_syncing", "ci_still_running"} {
		s := readySnapshot()
		s.DetailedMergeStatus = pending
		got := Decide(s)
		want := MergeVerdict{VerdictWaiting, "merge status " + pending}
		if got != want {
			t.Fatalf("status %q: got %+v, want %+v", pending, got, want)
		}
	}
}

func TestCursorRoundTripAndStrictValidation(t *testing.T) {
	b := Baseline{
		Head: "a1b2c3d4e5f6",
		CI: &BaselineCI{
			Key:        "4242",
			Status:     FinalFailed,
			FinishedAt: strPtr("2026-12-03T03:00:00Z"),
		},
		Verdict:            VerdictCIFailed,
		Draft:              true,
		ChangesRequestedBy: []string{"dave", "carol"},
		NotesThrough: &NotesThrough{
			At:  "2026-12-03T04:00:00Z",
			IDs: []string{"1", "2"},
		},
	}

	wire, err := EncodeCursor(b)
	if err != nil {
		t.Fatalf("EncodeCursor error: %v", err)
	}
	if !strings.HasPrefix(wire, "v2.") || strings.Contains(wire, "=") {
		t.Fatalf("invalid wire cursor: %q", wire)
	}

	decoded, err := DecodeCursor(wire)
	if err != nil {
		t.Fatalf("DecodeCursor error: %v", err)
	}
	if decoded.Head != b.Head || decoded.Verdict != b.Verdict || decoded.Draft != b.Draft {
		t.Fatalf("decoded mismatch: %+v", decoded)
	}
	if decoded.CI == nil || decoded.CI.Key != "4242" || decoded.CI.Status != FinalFailed ||
		decoded.CI.FinishedAt == nil || *decoded.CI.FinishedAt != "2026-12-03T03:00:00Z" {
		t.Fatalf("decoded ci mismatch: %+v", decoded.CI)
	}
	if !slices.Equal(decoded.ChangesRequestedBy, []string{"carol", "dave"}) {
		t.Fatalf("decoded changes_requested_by = %v, want [carol dave]", decoded.ChangesRequestedBy)
	}
	if decoded.NotesThrough == nil || decoded.NotesThrough.At != "2026-12-03T04:00:00Z" ||
		!slices.Equal(decoded.NotesThrough.IDs, []string{"1", "2"}) {
		t.Fatalf("decoded notes_through mismatch: %+v", decoded.NotesThrough)
	}

	extraJSON := `{"head":"abc","ci":null,"verdict":"WAITING","draft":false,"changes_requested_by":[],"notes_through":null,"extra":123}`
	extraWire := "v2." + base64.RawURLEncoding.EncodeToString([]byte(extraJSON))
	if _, err := DecodeCursor(extraWire); err != nil {
		t.Fatalf("expected extra keys tolerated, got %v", err)
	}

	encodeRaw := func(js string) string {
		return "v2." + base64.RawURLEncoding.EncodeToString([]byte(js))
	}

	padded := "v2." + base64.URLEncoding.EncodeToString([]byte(`{"head":"a","ci":null,"verdict":"READY","draft":false,"changes_requested_by":[],"notes_through":null}`))
	if !strings.Contains(padded, "=") {
		t.Fatal("test setup expected padding")
	}

	badCursors := []struct {
		name   string
		cursor string
	}{
		{"empty", ""},
		{"v1 cursor rejected", "v1." + base64.RawURLEncoding.EncodeToString([]byte(`{"head":"a","pipeline":null,"verdict":"READY","draft":false,"notes_through":null}`))},
		{"wrong version", "v3.e30"},
		{"empty payload", "v2."},
		{"padded base64", padded},
		{"bad base64 char", "v2.abc+def"},
		{"not json", "v2." + base64.RawURLEncoding.EncodeToString([]byte("not-json"))},
		{"json array", encodeRaw(`[]`)},
		{"trailing garbage", encodeRaw(`{"head":"a","ci":null,"verdict":"READY","draft":false,"changes_requested_by":[],"notes_through":null} trailing`)},
		{"missing verdict", encodeRaw(`{"head":"a","ci":null,"draft":false,"changes_requested_by":[],"notes_through":null}`)},
		{"missing draft", encodeRaw(`{"head":"a","ci":null,"verdict":"READY","changes_requested_by":[],"notes_through":null}`)},
		{"missing head", encodeRaw(`{"ci":null,"verdict":"READY","draft":false,"changes_requested_by":[],"notes_through":null}`)},
		{"missing ci", encodeRaw(`{"head":"a","verdict":"READY","draft":false,"changes_requested_by":[],"notes_through":null}`)},
		{"missing changes_requested_by", encodeRaw(`{"head":"a","ci":null,"verdict":"READY","draft":false,"notes_through":null}`)},
		{"missing notes_through", encodeRaw(`{"head":"a","ci":null,"verdict":"READY","draft":false,"changes_requested_by":[]}`)},
		{"legacy verdict PIPELINE_FAILED rejected", encodeRaw(`{"head":"a","ci":null,"verdict":"PIPELINE_FAILED","draft":false,"changes_requested_by":[],"notes_through":null}`)},
		{"non-final ci status", encodeRaw(`{"head":"a","ci":{"key":"7","status":"running","finished_at":null},"verdict":"WAITING","draft":false,"changes_requested_by":[],"notes_through":null}`)},
		{"ci key integer rejected", encodeRaw(`{"head":"a","ci":{"key":7,"status":"failed","finished_at":null},"verdict":"WAITING","draft":false,"changes_requested_by":[],"notes_through":null}`)},
		{"ci missing finished_at key", encodeRaw(`{"head":"a","ci":{"key":"7","status":"failed"},"verdict":"WAITING","draft":false,"changes_requested_by":[],"notes_through":null}`)},
		{"ci invalid finished_at", encodeRaw(`{"head":"a","ci":{"key":"7","status":"failed","finished_at":"yesterday"},"verdict":"WAITING","draft":false,"changes_requested_by":[],"notes_through":null}`)},
		{"changes_requested_by null", encodeRaw(`{"head":"a","ci":null,"verdict":"READY","draft":false,"changes_requested_by":null,"notes_through":null}`)},
		{"notes_through invalid timestamp", encodeRaw(`{"head":"a","ci":null,"verdict":"READY","draft":false,"changes_requested_by":[],"notes_through":{"at":"yesterday","ids":[]}}`)},
		{"notes_through non-string id", encodeRaw(`{"head":"a","ci":null,"verdict":"READY","draft":false,"changes_requested_by":[],"notes_through":{"at":"2026-12-03T04:00:00Z","ids":[1]}}`)},
	}

	for _, tc := range badCursors {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeCursor(tc.cursor)
			if err == nil {
				t.Fatalf("DecodeCursor(%s) expected error, got nil", tc.name)
			}
			mrErr, ok := err.(*MrError)
			if !ok || mrErr.Code != ErrInvalidArgument {
				t.Fatalf("DecodeCursor(%s) err = %#v, want INVALID_ARGUMENT", tc.name, err)
			}
		})
	}
}

func baseWatchSnapshot() MrSnapshot {
	return MrSnapshot{
		Forge:               ForgeGitLab,
		Username:            "me",
		State:               StateOpen,
		Draft:               false,
		Head:                "aaa111",
		DetailedMergeStatus: "ci_still_running",
		Conflicts:           false,
		CI: &CI{
			Status:     "running",
			URL:        testURL + "/pipelines/10",
			FinishedAt: nil,
			Failed:     []FailedCheck{},
			Pipeline: &PipelineDetail{
				ID:         10,
				Downstream: []Downstream{},
			},
		},
		CIKey:             "10",
		ProjectHasCI:      true,
		Reviews:           Reviews{Approved: true, ApprovalsLeft: 0, ApprovedBy: []string{"someone"}, ChangesRequestedBy: []string{}},
		UnresolvedThreads: []UnresolvedThread{},
		Notes:             []Note{},
	}
}

func makeNote(id, createdAt string) Note {
	return Note{
		ID:        id,
		Author:    "someone",
		Path:      strPtr("src/a.ts"),
		Body:      "note " + id,
		URL:       testURL + "#note_" + id,
		CreatedAt: createdAt,
		Thread:    threadPtr(ThreadUnresolved),
	}
}

func TestDetectChanges(t *testing.T) {
	t.Run("no changes against own baseline", func(t *testing.T) {
		mr := baseWatchSnapshot()
		mr.Notes = []Note{makeNote("1", "2026-12-03T04:00:00Z")}
		mr.Conflicts = true
		c := *mr.CI
		c.Status = "failed"
		mr.CI = &c
		changes, _ := DetectChanges(BaselineOf(mr, nil), mr)
		if len(changes) != 0 {
			t.Fatalf("expected 0 changes, got %+v", changes)
		}
	})

	t.Run("push fires once and clears CI baseline", func(t *testing.T) {
		failed := baseWatchSnapshot()
		c := *failed.CI
		c.Status = "failed"
		failed.CI = &c

		pushed := failed
		pushed.Head = "bbb222"
		changes, next := DetectChanges(BaselineOf(failed, nil), pushed)
		if len(changes) != 2 || changes[0].ChangeKind() != "pushed" || changes[1].ChangeKind() != "ci_finished" {
			t.Fatalf("got %+v", changes)
		}
		if again, _ := DetectChanges(next, pushed); len(again) != 0 {
			t.Fatalf("expected no duplicate changes, got %+v", again)
		}

		pushedNoCI := failed
		pushedNoCI.Head = "bbb222"
		pushedNoCI.CI = nil
		_, nextNoCI := DetectChanges(BaselineOf(failed, nil), pushedNoCI)
		if nextNoCI.CI != nil {
			t.Fatalf("expected CI cleared on push, got %+v", nextNoCI.CI)
		}
	})

	t.Run("CI retries and fillsTime", func(t *testing.T) {
		t1 := "2026-12-03T04:00:00Z"
		t2 := "2026-12-03T05:00:00Z"
		failedAt := func(fin *string, key string) MrSnapshot {
			s := baseWatchSnapshot()
			c := *s.CI
			c.Status = "failed"
			c.FinishedAt = fin
			s.CI = &c
			s.CIKey = key
			return s
		}
		noCI := baseWatchSnapshot()
		noCI.CI = nil

		runSeq := func(from Baseline, reads []MrSnapshot) ([][]string, Baseline) {
			b := from
			var all [][]string
			for _, r := range reads {
				ch, next := DetectChanges(b, r)
				b = next
				var kinds []string
				for _, c := range ch {
					if c.ChangeKind() != "verdict" {
						kinds = append(kinds, c.ChangeKind())
					}
				}
				all = append(all, kinds)
			}
			return all, b
		}

		kinds, _ := runSeq(BaselineOf(failedAt(&t1, "10"), nil), []MrSnapshot{noCI, failedAt(&t2, "10")})
		if len(kinds[0]) != 0 || len(kinds[1]) != 1 || kinds[1][0] != "ci_finished" {
			t.Fatalf("null CI retention failed: %+v", kinds)
		}

		kinds, _ = runSeq(BaselineOf(baseWatchSnapshot(), nil), []MrSnapshot{
			failedAt(&t1, "10"), baseWatchSnapshot(), failedAt(&t1, "10"), failedAt(&t2, "10"), failedAt(&t2, "10"),
		})
		wantCounts := []int{1, 0, 0, 1, 0}
		for i, wc := range wantCounts {
			if len(kinds[i]) != wc {
				t.Fatalf("retry step %d: got %v, want count %d", i, kinds[i], wc)
			}
		}

		kinds, _ = runSeq(BaselineOf(failedAt(nil, "10"), nil), []MrSnapshot{failedAt(&t1, "10"), failedAt(&t2, "10")})
		if len(kinds[0]) != 0 || len(kinds[1]) != 1 || kinds[1][0] != "ci_finished" {
			t.Fatalf("fillsTime failed: %+v", kinds)
		}

		kinds, _ = runSeq(BaselineOf(failedAt(&t2, "10"), nil), []MrSnapshot{failedAt(&t1, "10"), failedAt(&t2, "10")})
		if len(kinds[0]) != 0 || len(kinds[1]) != 0 {
			t.Fatalf("older finish rewound baseline: %+v", kinds)
		}

		kinds, _ = runSeq(BaselineOf(failedAt(&t1, "10"), nil), []MrSnapshot{failedAt(&t1, "11")})
		if len(kinds[0]) != 1 || kinds[0][0] != "ci_finished" {
			t.Fatalf("new CI key same time failed: %+v", kinds)
		}
	})

	t.Run("changes_requested wakes even while CI failed; approved_by alone without verdict flip stays silent", func(t *testing.T) {
		ciFailed := baseWatchSnapshot()
		c := *ciFailed.CI
		c.Status = "failed"
		ciFailed.CI = &c
		ciFailed.DetailedMergeStatus = "not_approved"
		ciFailed.Reviews = Reviews{Approved: false, ApprovalsLeft: 2, ApprovedBy: []string{}, ChangesRequestedBy: []string{}}

		base := BaselineOf(ciFailed, nil)

		// Partial approval (0 -> 1 of 2) with unchanged verdict must stay silent.
		partialApproved := ciFailed
		partialApproved.Reviews.ApprovalsLeft = 1
		partialApproved.Reviews.ApprovedBy = []string{"bob"}
		if ch, _ := DetectChanges(base, partialApproved); len(ch) != 0 {
			t.Fatalf("partial approval without verdict flip falsely woke: %+v", ch)
		}

		// Silent changes_requested while CI is failed MUST wake with changes_requested.
		reqAdded := partialApproved
		reqAdded.Reviews.ChangesRequestedBy = []string{"dave", "carol"}
		ch, next := DetectChanges(base, reqAdded)
		if len(ch) != 1 || ch[0].ChangeKind() != "changes_requested" {
			t.Fatalf("expected changes_requested change, got %+v", ch)
		}
		if !slices.Equal(ch[0].(ChangesRequestedChange).By, []string{"carol", "dave"}) {
			t.Fatalf("unexpected sorted By: %+v", ch[0])
		}

		// Reordered identical reviewers must not wake.
		reordered := reqAdded
		reordered.Reviews.ChangesRequestedBy = []string{"carol", "dave"}
		if ch2, _ := DetectChanges(next, reordered); len(ch2) != 0 {
			t.Fatalf("reordered changes_requested_by falsely woke: %+v", ch2)
		}

		// Clearing changes_requested wakes with empty By slice.
		cleared := reqAdded
		cleared.Reviews.ChangesRequestedBy = []string{}
		ch3, _ := DetectChanges(next, cleared)
		if len(ch3) != 1 || ch3[0].ChangeKind() != "changes_requested" || len(ch3[0].(ChangesRequestedChange).By) != 0 {
			t.Fatalf("expected cleared changes_requested, got %+v", ch3)
		}
	})

	t.Run("thread resolution is silent across timestamp spellings; real edit wakes", func(t *testing.T) {
		n1 := makeNote("1", "2026-12-03T04:00:00Z")
		s0 := baseWatchSnapshot()
		s0.Notes = []Note{n1}
		baseline := BaselineOf(s0, nil)

		for _, spelling := range []string{"2026-12-03T05:00:00Z", "2026-12-03T05:00:00.000Z", "2026-12-03T12:00:00+07:00"} {
			s := baseWatchSnapshot()
			resolved := n1
			resolved.EditedAt = strPtr("2026-12-03T05:00:00Z")
			resolved.ResolvedAt = strPtr(spelling)
			resolved.Thread = threadPtr(ThreadResolved)
			s.Notes = []Note{resolved}
			if ch, _ := DetectChanges(baseline, s); len(ch) != 0 {
				t.Fatalf("resolve spelling %q falsely woke: %+v", spelling, ch)
			}
		}

		sEdited := baseWatchSnapshot()
		edited := n1
		edited.EditedAt = strPtr("2026-12-03T05:00:01Z")
		edited.ResolvedAt = strPtr("2026-12-03T05:00:00Z")
		edited.Body = "reworded"
		sEdited.Notes = []Note{edited}
		ch, next := DetectChanges(baseline, sEdited)
		if len(ch) != 1 || ch[0].ChangeKind() != "comments" {
			t.Fatalf("real edit did not wake: %+v", ch)
		}
		if again, _ := DetectChanges(next, sEdited); len(again) != 0 {
			t.Fatalf("real edit woke twice: %+v", again)
		}
	})

	t.Run("same-second notes separated by id and never rewind", func(t *testing.T) {
		n1 := makeNote("1", "2026-12-03T04:00:00Z")
		s0 := baseWatchSnapshot()
		s0.Notes = []Note{n1}
		baseline := BaselineOf(s0, nil)

		n3 := makeNote("3", "2026-12-03T04:00:00.000Z")
		s1 := baseWatchSnapshot()
		s1.Notes = []Note{n1, n3}
		ch, next := DetectChanges(baseline, s1)
		if len(ch) != 1 {
			t.Fatalf("expected 1 change, got %+v", ch)
		}
		cc := ch[0].(CommentsChange)
		if len(cc.Comments) != 1 || cc.Comments[0].URL != n3.URL {
			t.Fatalf("got comments %+v", cc.Comments)
		}
		_, nextEmpty := DetectChanges(next, baseWatchSnapshot())
		if ch2, _ := DetectChanges(nextEmpty, s1); len(ch2) != 0 {
			t.Fatalf("notes_through rewound: %+v", ch2)
		}
	})

	t.Run("WAITING silent transition, draft independence, ended persistence", func(t *testing.T) {
		passed := baseWatchSnapshot()
		c := *passed.CI
		c.Status = "success"
		passed.CI = &c
		passed.DetailedMergeStatus = "checking"

		ready := passed
		ready.DetailedMergeStatus = "mergeable"

		ch, next := DetectChanges(BaselineOf(ready, nil), passed)
		if len(ch) != 0 || next.Verdict != VerdictWaiting {
			t.Fatalf("move into WAITING: ch=%+v next=%+v", ch, next)
		}
		ch2, _ := DetectChanges(next, ready)
		if len(ch2) != 1 {
			t.Fatalf("move out of WAITING: %+v", ch2)
		}
		vc := ch2[0].(VerdictChange)
		if vc.From != VerdictWaiting || vc.To != VerdictReady {
			t.Fatalf("got verdict change %+v", vc)
		}

		notApproved := passed
		notApproved.DetailedMergeStatus = "not_approved"
		draftMR := notApproved
		draftMR.Draft = true
		chDraft, _ := DetectChanges(BaselineOf(draftMR, nil), notApproved)
		if len(chDraft) != 1 || chDraft[0].(DraftChange).Draft != false {
			t.Fatalf("leaving draft: %+v", chDraft)
		}

		merged := baseWatchSnapshot()
		merged.State = StateMerged
		chM1, nextM := DetectChanges(BaselineOf(baseWatchSnapshot(), nil), merged)
		if len(chM1) != 2 || chM1[1].ChangeKind() != "ended" {
			t.Fatalf("merged first read: %+v", chM1)
		}
		chM2, _ := DetectChanges(nextM, merged)
		if len(chM2) != 1 || chM2[0].(EndedChange).State != StateMerged {
			t.Fatalf("merged second read: %+v", chM2)
		}

		locked := baseWatchSnapshot()
		locked.State = StateLocked
		chL, _ := DetectChanges(BaselineOf(baseWatchSnapshot(), nil), locked)
		for _, c := range chL {
			if c.ChangeKind() == "ended" {
				t.Fatalf("locked must not emit ended: %+v", chL)
			}
		}
	})
}

func TestSnippetRunes(t *testing.T) {
	body := strings.Repeat("é", 125)
	got := Snippet(body)
	if len([]rune(got)) != 120 {
		t.Fatalf("expected 120 runes, got %d", len([]rune(got)))
	}
	if Snippet("short") != "short" {
		t.Fatalf("short string modified")
	}
}

func TestNextStepsAndWireJSON(t *testing.T) {
	openHints := RenderHints(InspectSteps(testURL, "v2.abc", false))
	if len(openHints) != 2 || openHints[1] != "lak mr watch "+testURL+" --since v2.abc" {
		t.Fatalf("open inspect hints: %#v", openHints)
	}
	endedHints := RenderHints(InspectSteps(testURL, "v2.abc", true))
	if len(endedHints) != 1 || endedHints[0] != "It is merged or closed, so nothing more will change." {
		t.Fatalf("ended inspect hints: %#v", endedHints)
	}
	wokeEnded := RenderHints(WatchWokeSteps(testURL, "v2.abc", true))
	if len(wokeEnded) != 3 || wokeEnded[2] != "lak mr inspect "+testURL {
		t.Fatalf("woke ended hints: %#v", wokeEnded)
	}
	wokeOpen := RenderHints(WatchWokeSteps(testURL, "v2.abc", false))
	if len(wokeOpen) != 4 || wokeOpen[1] != "lak mr inspect "+testURL || wokeOpen[3] != "lak mr watch "+testURL+" --since v2.abc" {
		t.Fatalf("woke open hints: %#v", wokeOpen)
	}
	timedOutHints := RenderHints(WatchTimedOutSteps(testURL, "v2.abc"))
	if len(timedOutHints) != 2 || timedOutHints[1] != "lak mr watch "+testURL+" --since v2.abc" {
		t.Fatalf("timed_out hints: %#v", timedOutHints)
	}

	head := "a1b2c3"
	woke := WatchOutput{
		Status: WatchWoke,
		URL:    testURL,
		Head:   &head,
		Changes: []Change{
			CIFinishedChange{
				Kind:     "ci_finished",
				Status:   FinalSuccess,
				Failed:   []FailedCheck{},
				Pipeline: &PipelineDetail{ID: 10, Downstream: []Downstream{}},
			},
			ChangesRequestedChange{Kind: "changes_requested", By: []string{}},
			DraftChange{Kind: "draft", Draft: false},
		},
		Since: "v2.abc",
		Hints: []string{},
	}
	rawWoke, err := json.Marshal(woke)
	if err != nil {
		t.Fatalf("marshal woke: %v", err)
	}
	sWoke := string(rawWoke)
	for _, want := range []string{`"failed":[]`, `"downstream":[]`, `"by":[]`, `"draft":false`, `"hints":[]`} {
		if !strings.Contains(sWoke, want) {
			t.Fatalf("woke JSON missing %s: %s", want, sWoke)
		}
	}
	if strings.Contains(sWoke, `"checks"`) {
		t.Fatalf("GitLab ci_finished must omit checks: %s", sWoke)
	}

	to := WatchOutput{
		Status: WatchTimedOut,
		URL:    testURL,
		Since:  "v2.abc",
		Hints:  []string{},
	}
	rawTO, err := json.Marshal(to)
	if err != nil {
		t.Fatalf("marshal timed_out: %v", err)
	}
	sTO := string(rawTO)
	if strings.Contains(sTO, `"head"`) || strings.Contains(sTO, `"changes"`) {
		t.Fatalf("timed_out JSON must omit head and changes: %s", sTO)
	}
}

func TestEncodeCursorNoHTMLEscape(t *testing.T) {
	b := Baseline{
		Head:               "a<b&c>d",
		Verdict:            VerdictWaiting,
		Draft:              false,
		ChangesRequestedBy: []string{},
		NotesThrough: &NotesThrough{
			At:  "2026-12-03T04:00:00Z",
			IDs: []string{"1<2&3>"},
		},
	}
	cur, err := EncodeCursor(b)
	if err != nil {
		t.Fatalf("EncodeCursor: %v", err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(cur, "v2."))
	if err != nil {
		t.Fatalf("decode base64: %v", err)
	}
	if strings.Contains(string(raw), `\u003c`) || strings.Contains(string(raw), `\u003e`) || strings.Contains(string(raw), `\u0026`) {
		t.Fatalf("EncodeCursor HTML-escaped JSON: %s", string(raw))
	}
	if !strings.Contains(string(raw), `"a<b&c>d"`) || !strings.Contains(string(raw), `"1<2&3>"`) {
		t.Fatalf("unexpected encoded JSON: %s", string(raw))
	}
}
