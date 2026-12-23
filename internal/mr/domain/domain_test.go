package domain

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

const testURL = "https://gitlab.com/group/project/-/merge_requests/42"

func strPtr(s string) *string { return &s }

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
		Username:            "me",
		State:               StateOpened,
		Draft:               false,
		Head:                "abc123",
		DetailedMergeStatus: "mergeable",
		Conflicts:           false,
		Pipeline: &Pipeline{
			ID:         1,
			Status:     "success",
			URL:        "https://gitlab.com/p/1",
			FinishedAt: strPtr("2026-12-03T03:00:00Z"),
			FailedJobs: []Job{},
			Downstream: []Downstream{},
		},
		ProjectHasPipelines: true,
		Approvals:           Approvals{Approved: true, ApprovalsLeft: 0, ApprovedBy: []string{"someone"}},
		UnresolvedThreads:   []UnresolvedThread{},
		Notes:               []Note{},
	}
}

func TestDecide(t *testing.T) {
	withPipeline := func(status string) *Pipeline {
		p := *readySnapshot().Pipeline
		p.Status = status
		return &p
	}
	makeThreads := func(n int) []UnresolvedThread {
		out := make([]UnresolvedThread, n)
		for i := range n {
			out[i] = UnresolvedThread{Author: "someone", Body: "why?", URL: "#note"}
		}
		return out
	}

	// Ready cases
	if mv := Decide(readySnapshot()); mv.Verdict != VerdictReady || mv.Reason != "mergeable; pipeline 1 success" {
		t.Fatalf("got %+v", mv)
	}
	skipped := readySnapshot()
	skipped.Pipeline = withPipeline("skipped")
	if mv := Decide(skipped); mv.Verdict != VerdictReady || mv.Reason != "mergeable; pipeline 1 skipped" {
		t.Fatalf("got %+v", mv)
	}

	noCI := readySnapshot()
	noCI.Pipeline = nil
	noCI.ProjectHasPipelines = false
	if mv := Decide(noCI); mv.Verdict != VerdictReady || mv.Reason != "mergeable; project has no CI" {
		t.Fatalf("got %+v", mv)
	}

	noPipelineYet := readySnapshot()
	noPipelineYet.Pipeline = nil
	if mv := Decide(noPipelineYet); mv.Verdict != VerdictWaiting || mv.Reason != "no pipeline for the head commit yet" {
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
			want:   MergeVerdict{VerdictMergedOrClosed, "MR is merged"},
		},
		{
			name:   "closed outranks conflicts",
			mutate: func(s *MrSnapshot) { s.State = StateClosed; s.Conflicts = true },
			want:   MergeVerdict{VerdictMergedOrClosed, "MR is closed"},
		},
		{
			name:   "locked",
			mutate: func(s *MrSnapshot) { s.State = StateLocked },
			want:   MergeVerdict{VerdictMergedOrClosed, "MR is locked"},
		},
		{
			name:   "conflicts outranks CI",
			mutate: func(s *MrSnapshot) { s.Conflicts = true; s.Pipeline = withPipeline("running") },
			want:   MergeVerdict{VerdictConflicts, "merge conflicts with the target branch"},
		},
		{
			name:   "conflict merge status",
			mutate: func(s *MrSnapshot) { s.DetailedMergeStatus = "conflict" },
			want:   MergeVerdict{VerdictConflicts, "merge conflicts with the target branch"},
		},
		{
			name:   "pipeline failed outranks threads",
			mutate: func(s *MrSnapshot) { s.UnresolvedThreads = makeThreads(1); s.Pipeline = withPipeline("failed") },
			want:   MergeVerdict{VerdictPipelineFailed, "pipeline 1 failed"},
		},
		{
			name:   "pipeline canceled",
			mutate: func(s *MrSnapshot) { s.Pipeline = withPipeline("canceled") },
			want:   MergeVerdict{VerdictPipelineFailed, "pipeline 1 canceled"},
		},
		{
			name:   "pipeline manual outranks threads",
			mutate: func(s *MrSnapshot) { s.UnresolvedThreads = makeThreads(1); s.Pipeline = withPipeline("manual") },
			want:   MergeVerdict{VerdictNotMergeable, "pipeline 1 waits on a manual job"},
		},
		{
			name:   "pipeline running outranks threads",
			mutate: func(s *MrSnapshot) { s.UnresolvedThreads = makeThreads(1); s.Pipeline = withPipeline("running") },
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
			want:   MergeVerdict{VerdictNotMergeable, "MR is draft"},
		},
		{
			name:   "not_approved",
			mutate: func(s *MrSnapshot) { s.DetailedMergeStatus = "not_approved" },
			want:   MergeVerdict{VerdictNotMergeable, "merge status not_approved; only approval is pending"},
		},
		{
			name:   "blocked_status",
			mutate: func(s *MrSnapshot) { s.DetailedMergeStatus = "blocked_status" },
			want:   MergeVerdict{VerdictNotMergeable, "merge status blocked_status"},
		},
		{
			name:   "zero pipeline id uses checks wording for failed",
			mutate: func(s *MrSnapshot) { p := *s.Pipeline; p.ID = 0; p.Status = "failed"; s.Pipeline = &p },
			want:   MergeVerdict{VerdictPipelineFailed, "checks failed"},
		},
		{
			name:   "zero pipeline id uses checks wording for manual",
			mutate: func(s *MrSnapshot) { p := *s.Pipeline; p.ID = 0; p.Status = "manual"; s.Pipeline = &p },
			want:   MergeVerdict{VerdictNotMergeable, "checks wait on a manual job"},
		},
		{
			name:   "zero pipeline id uses checks wording for running",
			mutate: func(s *MrSnapshot) { p := *s.Pipeline; p.ID = 0; p.Status = "running"; s.Pipeline = &p },
			want:   MergeVerdict{VerdictWaiting, "checks running"},
		},
		{
			name:   "zero pipeline id uses checks wording for ready",
			mutate: func(s *MrSnapshot) { p := *s.Pipeline; p.ID = 0; p.Status = "success"; s.Pipeline = &p },
			want:   MergeVerdict{VerdictReady, "mergeable; checks success"},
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
		Pipeline: &BaselinePipeline{
			ID:         4242,
			Status:     FinalFailed,
			FinishedAt: strPtr("2026-12-03T03:00:00Z"),
		},
		Verdict: VerdictPipelineFailed,
		Draft:   true,
		NotesThrough: &NotesThrough{
			At:  "2026-12-03T04:00:00Z",
			IDs: []string{"1", "2"},
		},
	}

	wire, err := EncodeCursor(b)
	if err != nil {
		t.Fatalf("EncodeCursor error: %v", err)
	}
	if !strings.HasPrefix(wire, "v1.") || strings.Contains(wire, "=") {
		t.Fatalf("invalid wire cursor: %q", wire)
	}

	decoded, err := DecodeCursor(wire)
	if err != nil {
		t.Fatalf("DecodeCursor error: %v", err)
	}
	if decoded.Head != b.Head || decoded.Verdict != b.Verdict || decoded.Draft != b.Draft {
		t.Fatalf("decoded mismatch: %+v", decoded)
	}
	if decoded.Pipeline == nil || decoded.Pipeline.ID != 4242 || decoded.Pipeline.Status != FinalFailed ||
		decoded.Pipeline.FinishedAt == nil || *decoded.Pipeline.FinishedAt != "2026-12-03T03:00:00Z" {
		t.Fatalf("decoded pipeline mismatch: %+v", decoded.Pipeline)
	}
	if decoded.NotesThrough == nil || decoded.NotesThrough.At != "2026-12-03T04:00:00Z" ||
		len(decoded.NotesThrough.IDs) != 2 || decoded.NotesThrough.IDs[0] != "1" || decoded.NotesThrough.IDs[1] != "2" {
		t.Fatalf("decoded notes_through mismatch: %+v", decoded.NotesThrough)
	}

	// Extra keys should be tolerated (matching Effect Schema.Struct)
	extraJSON := `{"head":"abc","pipeline":null,"verdict":"WAITING","draft":false,"notes_through":null,"extra":123}`
	extraWire := "v1." + base64.RawURLEncoding.EncodeToString([]byte(extraJSON))
	if _, err := DecodeCursor(extraWire); err != nil {
		t.Fatalf("expected extra keys tolerated, got %v", err)
	}

	// Nil IDs in NotesThrough encodes as [] not null
	wireEmptyIDs, err := EncodeCursor(Baseline{
		Head:         "abc",
		Verdict:      VerdictReady,
		NotesThrough: &NotesThrough{At: "2026-12-03T04:00:00Z", IDs: nil},
	})
	if err != nil {
		t.Fatalf("EncodeCursor empty ids: %v", err)
	}
	if _, err := DecodeCursor(wireEmptyIDs); err != nil {
		t.Fatalf("DecodeCursor empty ids: %v", err)
	}

	encodeRaw := func(js string) string {
		return "v1." + base64.RawURLEncoding.EncodeToString([]byte(js))
	}

	padded := "v1." + base64.URLEncoding.EncodeToString([]byte(`{"head":"ab","pipeline":null,"verdict":"READY","draft":false,"notes_through":null}`))
	if !strings.Contains(padded, "=") {
		t.Fatal("test setup expected padding")
	}

	badCursors := []struct {
		name   string
		cursor string
	}{
		{"empty", ""},
		{"wrong version", "v2.e30"},
		{"empty payload", "v1."},
		{"padded base64", padded},
		{"bad base64 char", "v1.abc+def"},
		{"not json", "v1." + base64.RawURLEncoding.EncodeToString([]byte("not-json"))},
		{"json array", encodeRaw(`[]`)},
		{"trailing garbage", encodeRaw(`{"head":"a","pipeline":null,"verdict":"READY","draft":false,"notes_through":null} trailing`)},
		{"legacy missing verdict", encodeRaw(`{"head":"a","pipeline":null,"draft":false,"notes_through":null}`)},
		{"legacy missing draft", encodeRaw(`{"head":"a","pipeline":null,"verdict":"READY","notes_through":null}`)},
		{"missing head", encodeRaw(`{"pipeline":null,"verdict":"READY","draft":false,"notes_through":null}`)},
		{"missing pipeline", encodeRaw(`{"head":"a","verdict":"READY","draft":false,"notes_through":null}`)},
		{"missing notes_through", encodeRaw(`{"head":"a","pipeline":null,"verdict":"READY","draft":false}`)},
		{"head null", encodeRaw(`{"head":null,"pipeline":null,"verdict":"READY","draft":false,"notes_through":null}`)},
		{"draft string", encodeRaw(`{"head":"a","pipeline":null,"verdict":"READY","draft":"yes","notes_through":null}`)},
		{"draft null", encodeRaw(`{"head":"a","pipeline":null,"verdict":"READY","draft":null,"notes_through":null}`)},
		{"invalid verdict", encodeRaw(`{"head":"a","pipeline":null,"verdict":"UNKNOWN","draft":false,"notes_through":null}`)},
		{"non-final pipeline status", encodeRaw(`{"head":"a","pipeline":{"id":7,"status":"running","finished_at":null},"verdict":"WAITING","draft":false,"notes_through":null}`)},
		{"pipeline id string", encodeRaw(`{"head":"a","pipeline":{"id":"7","status":"failed","finished_at":null},"verdict":"WAITING","draft":false,"notes_through":null}`)},
		{"pipeline id float", encodeRaw(`{"head":"a","pipeline":{"id":7.5,"status":"failed","finished_at":null},"verdict":"WAITING","draft":false,"notes_through":null}`)},
		{"pipeline missing finished_at key", encodeRaw(`{"head":"a","pipeline":{"id":7,"status":"failed"},"verdict":"WAITING","draft":false,"notes_through":null}`)},
		{"pipeline invalid finished_at", encodeRaw(`{"head":"a","pipeline":{"id":7,"status":"failed","finished_at":"yesterday"},"verdict":"WAITING","draft":false,"notes_through":null}`)},
		{"notes_through invalid timestamp", encodeRaw(`{"head":"a","pipeline":null,"verdict":"READY","draft":false,"notes_through":{"at":"yesterday","ids":[]}}`)},
		{"notes_through null ids", encodeRaw(`{"head":"a","pipeline":null,"verdict":"READY","draft":false,"notes_through":{"at":"2026-12-03T04:00:00Z","ids":null}}`)},
		{"notes_through non-string id", encodeRaw(`{"head":"a","pipeline":null,"verdict":"READY","draft":false,"notes_through":{"at":"2026-12-03T04:00:00Z","ids":[1]}}`)},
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
		Username:            "me",
		State:               StateOpened,
		Draft:               false,
		Head:                "aaa111",
		DetailedMergeStatus: "ci_still_running",
		Conflicts:           false,
		Pipeline: &Pipeline{
			ID:         10,
			Status:     "running",
			URL:        testURL + "/pipelines/10",
			FinishedAt: nil,
			FailedJobs: []Job{},
			Downstream: []Downstream{},
		},
		ProjectHasPipelines: true,
		Approvals:           Approvals{Approved: true, ApprovalsLeft: 0, ApprovedBy: []string{"someone"}},
		UnresolvedThreads:   []UnresolvedThread{},
		Notes:               []Note{},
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
		p := *mr.Pipeline
		p.Status = "failed"
		mr.Pipeline = &p
		changes, _ := DetectChanges(BaselineOf(mr, nil), mr)
		if len(changes) != 0 {
			t.Fatalf("expected 0 changes, got %+v", changes)
		}
	})

	t.Run("push fires once and clears pipeline baseline", func(t *testing.T) {
		failed := baseWatchSnapshot()
		p := *failed.Pipeline
		p.Status = "failed"
		failed.Pipeline = &p

		pushed := failed
		pushed.Head = "bbb222"
		changes, next := DetectChanges(BaselineOf(failed, nil), pushed)
		if len(changes) != 2 || changes[0].ChangeKind() != "pushed" || changes[1].ChangeKind() != "pipeline_finished" {
			t.Fatalf("got %+v", changes)
		}
		if again, _ := DetectChanges(next, pushed); len(again) != 0 {
			t.Fatalf("expected no duplicate changes, got %+v", again)
		}

		pushedNoPipe := failed
		pushedNoPipe.Head = "bbb222"
		pushedNoPipe.Pipeline = nil
		_, nextNoPipe := DetectChanges(BaselineOf(failed, nil), pushedNoPipe)
		if nextNoPipe.Pipeline != nil {
			t.Fatalf("expected pipeline cleared on push, got %+v", nextNoPipe.Pipeline)
		}
	})

	t.Run("pipeline retries and fillsTime", func(t *testing.T) {
		t1 := "2026-12-03T04:00:00Z"
		t2 := "2026-12-03T05:00:00Z"
		failedAt := func(fin *string, id int64) MrSnapshot {
			s := baseWatchSnapshot()
			p := *s.Pipeline
			p.ID = id
			p.Status = "failed"
			p.FinishedAt = fin
			s.Pipeline = &p
			return s
		}
		noPipe := baseWatchSnapshot()
		noPipe.Pipeline = nil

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

		// 1. pipeline: null without push retains reported finish
		kinds, _ := runSeq(BaselineOf(failedAt(&t1, 10), nil), []MrSnapshot{noPipe, failedAt(&t2, 10)})
		if len(kinds[0]) != 0 || len(kinds[1]) != 1 || kinds[1][0] != "pipeline_finished" {
			t.Fatalf("null pipeline retention failed: %+v", kinds)
		}

		// 2. retry reported once per finish
		kinds, _ = runSeq(BaselineOf(baseWatchSnapshot(), nil), []MrSnapshot{
			failedAt(&t1, 10), baseWatchSnapshot(), failedAt(&t1, 10), failedAt(&t2, 10), failedAt(&t2, 10),
		})
		wantCounts := []int{1, 0, 0, 1, 0}
		for i, wc := range wantCounts {
			if len(kinds[i]) != wc {
				t.Fatalf("retry step %d: got %v, want count %d", i, kinds[i], wc)
			}
		}

		// 3. baseline without finished_at takes time silently via fillsTime, then reports later retry
		kinds, _ = runSeq(BaselineOf(failedAt(nil, 10), nil), []MrSnapshot{failedAt(&t1, 10), failedAt(&t2, 10)})
		if len(kinds[0]) != 0 || len(kinds[1]) != 1 || kinds[1][0] != "pipeline_finished" {
			t.Fatalf("fillsTime failed: %+v", kinds)
		}

		// 4. older finish time does not rewind
		kinds, _ = runSeq(BaselineOf(failedAt(&t2, 10), nil), []MrSnapshot{failedAt(&t1, 10), failedAt(&t2, 10)})
		if len(kinds[0]) != 0 || len(kinds[1]) != 0 {
			t.Fatalf("older finish rewound baseline: %+v", kinds)
		}

		// 5. new pipeline id at same timestamp fires
		kinds, _ = runSeq(BaselineOf(failedAt(&t1, 10), nil), []MrSnapshot{failedAt(&t1, 11)})
		if len(kinds[0]) != 1 || kinds[0][0] != "pipeline_finished" {
			t.Fatalf("new pipeline id same time failed: %+v", kinds)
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
		// Dropping older notes does not rewind notes_through
		_, nextEmpty := DetectChanges(next, baseWatchSnapshot())
		if ch2, _ := DetectChanges(nextEmpty, s1); len(ch2) != 0 {
			t.Fatalf("notes_through rewound: %+v", ch2)
		}
	})

	t.Run("WAITING silent transition, draft independence, ended persistence", func(t *testing.T) {
		passed := baseWatchSnapshot()
		p := *passed.Pipeline
		p.Status = "success"
		passed.Pipeline = &p
		passed.DetailedMergeStatus = "checking"

		ready := passed
		ready.DetailedMergeStatus = "mergeable"

		// Moving into WAITING is silent, moving out reports from=WAITING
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

		// Leaving draft wakes even when verdict remains NOT_MERGEABLE
		notApproved := passed
		notApproved.DetailedMergeStatus = "not_approved"
		draftMR := notApproved
		draftMR.Draft = true
		chDraft, _ := DetectChanges(BaselineOf(draftMR, nil), notApproved)
		if len(chDraft) != 1 || chDraft[0].(DraftChange).Draft != false {
			t.Fatalf("leaving draft: %+v", chDraft)
		}

		// Ended fires on every read; locked does NOT emit ended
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
	// 125 multi-byte runes: truncates cleanly to 120 runes without splitting UTF-8.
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
	openHints := RenderHints(InspectSteps(testURL, "v1.abc", false))
	if len(openHints) != 2 || openHints[1] != "lak mr watch "+testURL+" --since v1.abc" {
		t.Fatalf("open inspect hints: %#v", openHints)
	}
	endedHints := RenderHints(InspectSteps(testURL, "v1.abc", true))
	if len(endedHints) != 1 || endedHints[0] != "It is merged or closed, so nothing more will change." {
		t.Fatalf("ended inspect hints: %#v", endedHints)
	}
	wokeEnded := RenderHints(WatchWokeSteps(testURL, "v1.abc", true))
	if len(wokeEnded) != 3 || wokeEnded[2] != "lak mr inspect "+testURL {
		t.Fatalf("woke ended hints: %#v", wokeEnded)
	}
	wokeOpen := RenderHints(WatchWokeSteps(testURL, "v1.abc", false))
	if len(wokeOpen) != 4 || wokeOpen[1] != "lak mr inspect "+testURL || wokeOpen[3] != "lak mr watch "+testURL+" --since v1.abc" {
		t.Fatalf("woke open hints: %#v", wokeOpen)
	}
	timedOutHints := RenderHints(WatchTimedOutSteps(testURL, "v1.abc"))
	if len(timedOutHints) != 2 || timedOutHints[1] != "lak mr watch "+testURL+" --since v1.abc" {
		t.Fatalf("timed_out hints: %#v", timedOutHints)
	}

	// Verify wire JSON shape: draft:false, failed_jobs:[], downstream:[], timed_out omits head & changes
	head := "a1b2c3"
	woke := WatchOutput{
		Status: WatchWoke,
		URL:    testURL,
		Head:   &head,
		Changes: []Change{
			PipelineFinishedChange{Kind: "pipeline_finished", Status: FinalSuccess, FailedJobs: []Job{}, Downstream: []Downstream{}},
			DraftChange{Kind: "draft", Draft: false},
		},
		Since: "v1.abc",
		Hints: []string{},
	}
	rawWoke, err := json.Marshal(woke)
	if err != nil {
		t.Fatalf("marshal woke: %v", err)
	}
	sWoke := string(rawWoke)
	for _, want := range []string{`"failed_jobs":[]`, `"downstream":[]`, `"draft":false`, `"hints":[]`} {
		if !strings.Contains(sWoke, want) {
			t.Fatalf("woke JSON missing %s: %s", want, sWoke)
		}
	}

	to := WatchOutput{
		Status: WatchTimedOut,
		URL:    testURL,
		Since:  "v1.abc",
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
		Head:    "a<b&c>d",
		Verdict: VerdictWaiting,
		Draft:   false,
		NotesThrough: &NotesThrough{
			At:  "2026-12-03T04:00:00Z",
			IDs: []string{"1<2&3>"},
		},
	}
	cur, err := EncodeCursor(b)
	if err != nil {
		t.Fatalf("EncodeCursor: %v", err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(cur, "v1."))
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
