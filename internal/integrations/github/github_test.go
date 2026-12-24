package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaduc079/local-agent-kit/internal/mr"
	"github.com/vaduc079/local-agent-kit/internal/mr/domain"
)

const (
	testHead = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testPR   = "https://github.com/octocat/hello-world/pull/42"
)

func testRef(t *testing.T) domain.MrRef {
	t.Helper()
	ref, err := domain.ParseMrRef(testPR)
	if err != nil {
		t.Fatalf("ParseMrRef: %v", err)
	}
	return ref
}

type gqlReqPayload struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

func makePRPayload(overrides map[string]any, repoOverrides map[string]any) map[string]any {
	prObj := map[string]any{
		"state":            "OPEN",
		"isDraft":          false,
		"headRefOid":       testHead,
		"checksUrl":        testPR + "/checks",
		"mergeable":        "MERGEABLE",
		"mergeStateStatus": "CLEAN",
		"reviewDecision":   "APPROVED",
		"baseRef": map[string]any{
			"refUpdateRule": map[string]any{
				"requiredApprovingReviewCount": 1,
				"requiredStatusCheckContexts":  []string{},
			},
		},
		"latestOpinionatedReviews": map[string]any{
			"nodes": []any{
				map[string]any{"state": "APPROVED", "author": map[string]any{"login": "bob"}},
			},
		},
		"statusCheckRollup": map[string]any{
			"contexts": map[string]any{
				"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
				"nodes": []any{
					map[string]any{
						"__typename":  "CheckRun",
						"databaseId":  500,
						"name":        "test",
						"status":      "COMPLETED",
						"conclusion":  "SUCCESS",
						"completedAt": "2026-12-01T10:00:00Z",
						"detailsUrl":  "https://github.com/octocat/hello-world/actions/runs/900/job/500",
						"url":         "https://github.com/octocat/hello-world/runs/500",
						"isRequired":  false,
					},
				},
			},
		},
		"comments": map[string]any{
			"pageInfo": map[string]any{"hasPreviousPage": false, "startCursor": nil},
			"nodes":    []any{},
		},
		"reviews": map[string]any{
			"pageInfo": map[string]any{"hasPreviousPage": false, "startCursor": nil},
			"nodes":    []any{},
		},
		"reviewThreads": map[string]any{
			"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
			"nodes":    []any{},
		},
	}
	for k, v := range overrides {
		prObj[k] = v
	}
	repoObj := map[string]any{
		"workflows": map[string]any{
			"entries": []any{map[string]any{"name": "ci.yml"}},
		},
		"pullRequest": prObj,
	}
	for k, v := range repoOverrides {
		repoObj[k] = v
	}
	return map[string]any{
		"data": map[string]any{
			"viewer":     map[string]any{"login": "alice"},
			"repository": repoObj,
		},
	}
}

func TestTokenProviderPrecedenceAndZeroSpawns(t *testing.T) {
	t.Run("env precedence GH_TOKEN > GITHUB_TOKEN with zero gh spawns", func(t *testing.T) {
		var spawns atomic.Int32
		env := map[string]string{
			"GH_TOKEN":     "gho-1",
			"GITHUB_TOKEN": "ghp-2",
		}
		p := NewDefaultTokenProvider(func(k string) string { return env[k] })
		p.runGhToken = func(context.Context) (string, error) {
			spawns.Add(1)
			return "from-gh", nil
		}
		tok, err := p.Resolve(context.Background())
		if err != nil || tok.Value != "gho-1" {
			t.Fatalf("got %+v err=%v", tok, err)
		}

		delete(env, "GH_TOKEN")
		p2 := NewDefaultTokenProvider(func(k string) string { return env[k] })
		p2.runGhToken = func(context.Context) (string, error) {
			spawns.Add(1)
			return "from-gh", nil
		}
		tok2, err := p2.Resolve(context.Background())
		if err != nil || tok2.Value != "ghp-2" {
			t.Fatalf("got %+v err=%v", tok2, err)
		}
		if spawns.Load() != 0 {
			t.Fatalf("expected 0 gh spawns, got %d", spawns.Load())
		}
	})

	t.Run("hosts.yml flat and multi-account parsing with zero spawns", func(t *testing.T) {
		cases := []struct {
			name string
			yaml string
			want string
		}{
			{
				name: "flat hosts.yml",
				yaml: "github.com:\n    oauth_token: \"gho_flat_123\" # comment\n    user: alice\n    git_protocol: ssh\n",
				want: "gho_flat_123",
			},
			{
				name: "multi-account with active user declared after users block",
				yaml: strings.Join([]string{
					"enterprise.example.com:",
					"    oauth_token: wrong_host",
					"github.com:",
					"    git_protocol: ssh",
					"    users:",
					"        bob:",
					"            oauth_token: gho_bob",
					"        alice:",
					"            oauth_token: gho_alice",
					"    user: alice",
				}, "\n"),
				want: "gho_alice",
			},
			{
				name: "multi-account single user without active user field",
				yaml: "github.com:\n  users:\n    alice:\n      oauth_token: gho_only\n",
				want: "gho_only",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var spawns atomic.Int32
				p := NewDefaultTokenProvider(func(k string) string {
					if k == "XDG_CONFIG_HOME" {
						return "/fake/xdg"
					}
					return ""
				})
				p.readFile = func(path string) ([]byte, error) {
					if path == "/fake/xdg/gh/hosts.yml" {
						return []byte(tc.yaml), nil
					}
					return nil, errors.New("not found")
				}
				p.runGhToken = func(context.Context) (string, error) {
					spawns.Add(1)
					return "", nil
				}
				tok, err := p.Resolve(context.Background())
				if err != nil || tok.Value != tc.want {
					t.Fatalf("got %+v err=%v, want %q", tok, err, tc.want)
				}
				if spawns.Load() != 0 {
					t.Fatalf("expected 0 spawns, got %d", spawns.Load())
				}
			})
		}
	})

	t.Run("active user in keyring does not fall back to another account's plaintext token", func(t *testing.T) {
		var spawns atomic.Int32
		yaml := strings.Join([]string{
			"github.com:",
			"    git_protocol: ssh",
			"    users:",
			"        bob:",
			"            oauth_token: gho_bob_wrong_account",
			"        alice:",
			"    user: alice",
		}, "\n")
		p := NewDefaultTokenProvider(func(k string) string {
			if k == "XDG_CONFIG_HOME" {
				return "/fake/xdg"
			}
			return ""
		})
		p.readFile = func(path string) ([]byte, error) {
			if path == "/fake/xdg/gh/hosts.yml" {
				return []byte(yaml), nil
			}
			return nil, errors.New("not found")
		}
		p.runGhToken = func(context.Context) (string, error) {
			spawns.Add(1)
			return "gho_alice_keyring\n", nil
		}
		tok, err := p.Resolve(context.Background())
		if err != nil || tok.Value != "gho_alice_keyring" {
			t.Fatalf("got %+v err=%v, want gho_alice_keyring", tok, err)
		}
		if spawns.Load() != 1 {
			t.Fatalf("expected 1 gh spawn for keyring active user, got %d", spawns.Load())
		}
	})

	t.Run("keyring-only hosts.yml falls back to cached gh auth token and invalidates on 401", func(t *testing.T) {
		var tokVal atomic.Value
		tokVal.Store("")
		var spawns atomic.Int32

		p := NewDefaultTokenProvider(func(k string) string {
			if k == "GH_CONFIG_DIR" {
				return "/fake/gh"
			}
			return ""
		})
		p.readFile = func(path string) ([]byte, error) {
			if path == "/fake/gh/hosts.yml" {
				return []byte("github.com:\n    git_protocol: ssh\n    users:\n        alice:\n    user: alice\n"), nil
			}
			return nil, errors.New("not found")
		}
		p.runGhToken = func(context.Context) (string, error) {
			spawns.Add(1)
			v := tokVal.Load().(string)
			if v == "" {
				return "", errors.New("not logged in")
			}
			return v + "\n", nil
		}

		if tok, _ := p.Resolve(context.Background()); tok.Value != "" {
			t.Fatalf("expected empty token, got %+v", tok)
		}

		tokVal.Store("gho_stale")
		for range 3 {
			tok, err := p.Resolve(context.Background())
			if err != nil || tok.Value != "gho_stale" {
				t.Fatalf("got %+v err=%v", tok, err)
			}
		}
		if spawns.Load() != 2 {
			t.Fatalf("expected 2 spawns (unlogged + cached), got %d", spawns.Load())
		}

		tokVal.Store("gho_fresh")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Header.Get("Authorization") != "Bearer gho_fresh" {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": "Bad credentials"})
				return
			}
			_ = json.NewEncoder(w).Encode(makePRPayload(nil, nil))
		}))
		defer srv.Close()

		forge := NewForge(NewClient(p, WithBaseURL(srv.URL)))
		_, err := forge.Read(context.Background(), testRef(t), mr.ReadOptions{})
		var mrErr *domain.MrError
		if !errors.As(err, &mrErr) || mrErr.Code != domain.ErrForgeUnavailable {
			t.Fatalf("expected FORGE_UNAVAILABLE on 401, got %v", err)
		}
		snap, err := forge.Read(context.Background(), testRef(t), mr.ReadOptions{})
		if err != nil || snap == nil || snap.Head != testHead {
			t.Fatalf("expected recovery after 401 invalidation, got snap=%+v err=%v", snap, err)
		}
	})
}

func TestConfigPrecedenceAndGHConfigDirIsolation(t *testing.T) {
	t.Run("XDG_CONFIG_HOME outranks UserConfigDir and HOME/.config", func(t *testing.T) {
		files := map[string]string{
			filepath.Join("/custom/xdg", "gh", "hosts.yml"):                              "github.com:\n  oauth_token: from-xdg\n",
			filepath.Join("/Users/alice/Library/Application Support", "gh", "hosts.yml"): "github.com:\n  oauth_token: from-ucd\n",
			filepath.Join("/Users/alice", ".config", "gh", "hosts.yml"):                  "github.com:\n  oauth_token: from-home\n",
		}
		env := map[string]string{"XDG_CONFIG_HOME": "/custom/xdg", "HOME": "/Users/alice"}
		makeProvider := func() *DefaultTokenProvider {
			p := NewDefaultTokenProvider(func(k string) string { return env[k] })
			p.userConfigDir = func() (string, error) { return "/Users/alice/Library/Application Support", nil }
			p.readFile = func(path string) ([]byte, error) {
				if data, ok := files[path]; ok {
					return []byte(data), nil
				}
				return nil, errors.New("not found")
			}
			p.runGhToken = func(context.Context) (string, error) { return "", errors.New("no gh") }
			return p
		}

		if tok, _ := makeProvider().Resolve(context.Background()); tok.Value != "from-xdg" {
			t.Fatalf("got %+v, want from-xdg", tok)
		}
		delete(files, filepath.Join("/custom/xdg", "gh", "hosts.yml"))
		if tok, _ := makeProvider().Resolve(context.Background()); tok.Value != "from-ucd" {
			t.Fatalf("got %+v, want from-ucd", tok)
		}
		delete(files, filepath.Join("/Users/alice/Library/Application Support", "gh", "hosts.yml"))
		if tok, _ := makeProvider().Resolve(context.Background()); tok.Value != "from-home" {
			t.Fatalf("got %+v, want from-home", tok)
		}
	})

	t.Run("GH_CONFIG_DIR isolates config lookup from default hosts.yml", func(t *testing.T) {
		files := map[string]string{
			filepath.Join("/custom/gh", "hosts.yml"):                    "github.com:\n  user: alice\n",
			filepath.Join("/Users/alice", ".config", "gh", "hosts.yml"): "github.com:\n  oauth_token: default-profile-token\n",
		}
		env := map[string]string{"GH_CONFIG_DIR": "/custom/gh", "HOME": "/Users/alice"}
		p := NewDefaultTokenProvider(func(k string) string { return env[k] })
		p.userConfigDir = func() (string, error) { return "/Users/alice/Library/Application Support", nil }
		p.readFile = func(path string) ([]byte, error) {
			if data, ok := files[path]; ok {
				return []byte(data), nil
			}
			return nil, errors.New("not found")
		}
		p.runGhToken = func(context.Context) (string, error) { return "from-isolated-keyring\n", nil }

		tok, err := p.Resolve(context.Background())
		if err != nil || tok.Value != "from-isolated-keyring" {
			t.Fatalf("got %+v err=%v, want from-isolated-keyring (must not read default profile)", tok, err)
		}
	})
}

func TestForgeFullSnapshotMappingAndHTTP2(t *testing.T) {
	var seenProto, seenAuth, seenUA atomic.Value
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenProto.Store(r.Proto)
		seenAuth.Store(r.Header.Get("Authorization"))
		seenUA.Store(r.Header.Get("User-Agent"))
		w.Header().Set("Content-Type", "application/json")

		payload := makePRPayload(map[string]any{
			"isDraft":          true,
			"mergeable":        "MERGEABLE",
			"mergeStateStatus": "BLOCKED",
			"reviewDecision":   "REVIEW_REQUIRED",
			"baseRef": map[string]any{
				"refUpdateRule": map[string]any{
					"requiredApprovingReviewCount": 2,
					"requiredStatusCheckContexts":  []string{"unit"},
				},
			},
			"latestOpinionatedReviews": map[string]any{
				"nodes": []any{
					map[string]any{"state": "APPROVED", "author": map[string]any{"login": "bob"}},
					map[string]any{"state": "CHANGES_REQUESTED", "author": map[string]any{"login": "carol"}},
				},
			},
			"statusCheckRollup": map[string]any{
				"contexts": map[string]any{
					"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
					"nodes": []any{
						nil, // nullable GraphQL union node must be ignored safely
						map[string]any{
							"__typename":  "CheckRun",
							"databaseId":  501,
							"name":        "unit",
							"status":      "COMPLETED",
							"conclusion":  "FAILURE",
							"completedAt": "2026-12-01T10:05:00Z",
							"detailsUrl":  "https://github.com/octocat/hello-world/actions/runs/901/job/501",
							"url":         "https://github.com/octocat/hello-world/runs/501",
							"isRequired":  true,
						},
						map[string]any{
							"__typename":  "CheckRun",
							"databaseId":  502,
							"name":        "lint",
							"status":      "COMPLETED",
							"conclusion":  "SKIPPED",
							"completedAt": "2026-12-01T10:02:00Z",
							"detailsUrl":  nil,
							"url":         "https://github.com/octocat/hello-world/runs/502",
							"isRequired":  false,
						},
						map[string]any{
							"__typename": "StatusContext",
							"context":    "external/ci",
							"state":      "ERROR",
							"targetUrl":  "https://ci.example.com/build/7",
							"createdAt":  "2026-12-01T10:01:00Z",
							"updatedAt":  "2026-12-01T10:06:00Z",
							"isRequired": false,
						},
					},
				},
			},
			"comments": map[string]any{
				"pageInfo": map[string]any{"hasPreviousPage": false, "startCursor": nil},
				"nodes": []any{
					map[string]any{
						"id": "IC_1", "body": "top-level comment", "createdAt": "2026-12-01T09:00:00Z",
						"lastEditedAt": "2026-12-01T09:30:00Z", "url": testPR + "#issuecomment-1",
						"author": map[string]any{"login": "bob"},
					},
				},
			},
			"reviews": map[string]any{
				"pageInfo": map[string]any{"hasPreviousPage": false, "startCursor": nil},
				"nodes": []any{
					map[string]any{
						"id": "PRR_pending", "state": "PENDING", "body": "draft review",
						"submittedAt": nil, "createdAt": "2026-12-01T09:05:00Z", "lastEditedAt": nil,
						"url": testPR + "#pullrequestreview-0", "author": map[string]any{"login": "alice"},
					},
					map[string]any{
						"id": "PRR_empty", "state": "APPROVED", "body": "   ",
						"submittedAt": "2026-12-01T09:10:00Z", "createdAt": "2026-12-01T09:10:00Z", "lastEditedAt": nil,
						"url": testPR + "#pullrequestreview-1", "author": map[string]any{"login": "bob"},
					},
					map[string]any{
						"id": "PRR_body", "state": "CHANGES_REQUESTED", "body": "Please add tests",
						"submittedAt": "2026-12-01T09:20:00Z", "createdAt": "2026-12-01T09:15:00Z", "lastEditedAt": nil,
						"url": testPR + "#pullrequestreview-2", "author": map[string]any{"login": "carol"},
					},
				},
			},
			"reviewThreads": map[string]any{
				"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
				"nodes": []any{
					map[string]any{
						"id": "PRRT_1", "isResolved": false, "isOutdated": true, "path": "internal/app.go", "line": nil, "originalLine": 88,
						"comments": map[string]any{
							"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
							"nodes": []any{
								map[string]any{
									"id": "PRRC_1", "state": "SUBMITTED", "body": "fix edge case",
									"createdAt": "2026-12-01T09:15:00Z", "lastEditedAt": nil,
									"url": testPR + "#discussion_r1", "path": "internal/app.go",
									"author": map[string]any{"login": "carol"},
								},
								map[string]any{
									"id": "PRRC_pending", "state": "PENDING", "body": "my unsubmitted reply",
									"createdAt": "2026-12-01T09:25:00Z", "lastEditedAt": nil,
									"url": testPR + "#discussion_r2", "path": "internal/app.go",
									"author": map[string]any{"login": "alice"},
								},
							},
						},
					},
					map[string]any{
						"id": "PRRT_2", "isResolved": true, "path": "README.md",
						"comments": map[string]any{
							"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
							"nodes": []any{
								map[string]any{
									"id": "PRRC_3", "state": "SUBMITTED", "body": "typo fixed",
									"createdAt": "2026-12-01T08:30:00Z", "lastEditedAt": nil,
									"url": testPR + "#discussion_r3", "path": "README.md",
									"author": map[string]any{"login": "alice"},
								},
							},
						},
					},
				},
			},
		}, nil)
		_ = json.NewEncoder(w).Encode(payload)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	client := NewClient(
		StaticTokenProvider{Token: Token{Value: "gho-secret"}},
		WithBaseURL(srv.URL),
		WithHTTPClient(srv.Client()),
	)
	snap, err := NewForge(client).Read(context.Background(), testRef(t), mr.ReadOptions{})
	if err != nil {
		t.Fatalf("Read error: %v", err)
	}
	if seenProto.Load() != "HTTP/2.0" {
		t.Fatalf("expected HTTP/2.0, got %v", seenProto.Load())
	}
	if seenAuth.Load() != "Bearer gho-secret" {
		t.Fatalf("unexpected auth header: %v", seenAuth.Load())
	}
	if seenUA.Load() != "lak" {
		t.Fatalf("unexpected User-Agent: %v", seenUA.Load())
	}
	if snap.Forge != domain.ForgeGitHub || snap.Username != "alice" || snap.State != domain.StateOpen || !snap.Draft || snap.DetailedMergeStatus != "not_approved" {
		t.Fatalf("unexpected snap basics: %+v", snap)
	}
	if snap.Reviews.Approved || snap.Reviews.ApprovalsLeft != 1 ||
		!slices.Equal(snap.Reviews.ApprovedBy, []string{"bob"}) ||
		!slices.Equal(snap.Reviews.ChangesRequestedBy, []string{"carol"}) {
		t.Fatalf("unexpected reviews: %+v", snap.Reviews)
	}
	if snap.CI == nil || snap.CI.Status != "failed" || snap.CI.Pipeline != nil || snap.CI.Checks == nil {
		t.Fatalf("unexpected CI: %+v", snap.CI)
	}
	if snap.CI.Checks.Total != 3 || snap.CI.Checks.Passed != 1 || snap.CI.Checks.Failed != 2 || snap.CI.Checks.Pending != 0 {
		t.Fatalf("unexpected checks counts: %+v", snap.CI.Checks)
	}
	// Required check finished at 10:05:00Z; optional StatusContext finished at 10:06:00Z.
	if snap.CI.FinishedAt == nil || *snap.CI.FinishedAt != "2026-12-01T10:05:00Z" {
		t.Fatalf("expected required-gated finishedAt 10:05:00Z, got %v", snap.CI.FinishedAt)
	}
	if len(snap.CI.Failed) != 2 ||
		snap.CI.Failed[0].Name != "unit" || snap.CI.Failed[0].Required == nil || !*snap.CI.Failed[0].Required ||
		snap.CI.Failed[1].Name != "external/ci" || snap.CI.Failed[1].Required == nil || *snap.CI.Failed[1].Required ||
		snap.CI.Failed[1].URL != "https://ci.example.com/build/7" {
		t.Fatalf("unexpected failed checks: %+v", snap.CI.Failed)
	}
	if len(snap.UnresolvedThreads) != 1 || snap.UnresolvedThreads[0].Body != "fix edge case" ||
		*snap.UnresolvedThreads[0].Path != "internal/app.go" ||
		snap.UnresolvedThreads[0].Line == nil || *snap.UnresolvedThreads[0].Line != 88 ||
		snap.UnresolvedThreads[0].Outdated == nil || !*snap.UnresolvedThreads[0].Outdated {
		t.Fatalf("unexpected unresolved threads: %+v", snap.UnresolvedThreads)
	}
	// Notes sorted oldest-first: PRRC_3 (08:30), IC_1 (09:00), PRRC_1 (09:15), PRR_body (09:20).
	// PENDING review, empty APPROVED review, and PENDING review comment are excluded.
	wantIDs := []string{"PRRC_3", "IC_1", "PRRC_1", "PRR_body"}
	gotIDs := make([]string, len(snap.Notes))
	for i, n := range snap.Notes {
		gotIDs[i] = n.ID
	}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("notes order = %v, want %v", gotIDs, wantIDs)
	}
	if snap.Notes[0].Thread == nil || *snap.Notes[0].Thread != domain.ThreadResolved {
		t.Fatalf("expected PRRC_3 thread=resolved, got %v", snap.Notes[0].Thread)
	}
	if snap.Notes[1].EditedAt == nil || *snap.Notes[1].EditedAt != "2026-12-01T09:30:00Z" {
		t.Fatalf("expected IC_1 edited_at, got %v", snap.Notes[1].EditedAt)
	}
	if snap.Notes[2].Thread == nil || *snap.Notes[2].Thread != domain.ThreadUnresolved {
		t.Fatalf("expected PRRC_1 thread=unresolved, got %v", snap.Notes[2].Thread)
	}
}

func TestSubmittedReviewCommentUsesPublishedAtAndIgnoresPreSubmitEdit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		payload := makePRPayload(map[string]any{
			"comments": map[string]any{
				"pageInfo": map[string]any{"hasPreviousPage": false, "startCursor": nil},
				"nodes": []any{
					map[string]any{
						"id": "IC_mid", "body": "middle comment", "createdAt": "2026-12-01T10:05:00Z",
						"lastEditedAt": nil, "url": testPR + "#ic-mid", "author": map[string]any{"login": "alice"},
					},
				},
			},
			"reviews": map[string]any{
				"pageInfo": map[string]any{"hasPreviousPage": false, "startCursor": nil},
				"nodes": []any{
					map[string]any{
						"id": "PRR_sub", "state": "COMMENTED", "body": "review summary",
						"createdAt": "2026-12-01T10:00:00Z", "lastEditedAt": "2026-12-01T10:02:00Z",
						"submittedAt": "2026-12-01T10:10:00Z", "url": testPR + "#prr-sub",
						"author": map[string]any{"login": "bob"},
					},
				},
			},
			"reviewThreads": map[string]any{
				"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
				"nodes": []any{
					map[string]any{
						"id": "PRRT_1", "isResolved": false, "path": "a.go",
						"comments": map[string]any{
							"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
							"nodes": []any{
								map[string]any{
									"id": "PRRC_sub", "state": "SUBMITTED", "body": "inline drafted early",
									"createdAt": "2026-12-01T10:00:00Z", "lastEditedAt": "2026-12-01T10:03:00Z",
									"publishedAt": "2026-12-01T10:10:00Z", "url": testPR + "#prrc-sub",
									"path": "a.go", "author": map[string]any{"login": "bob"},
								},
							},
						},
					},
				},
			},
		}, nil)
		_ = json.NewEncoder(w).Encode(payload)
	}))
	defer srv.Close()

	snap, err := NewForge(NewClient(StaticTokenProvider{Token: Token{Value: "tok"}}, WithBaseURL(srv.URL))).
		Read(context.Background(), testRef(t), mr.ReadOptions{})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}

	baseline := domain.Baseline{
		Head:               snap.Head,
		CI:                 &domain.BaselineCI{Key: snap.CIKey, Status: domain.FinalSuccess, FinishedAt: snap.CI.FinishedAt},
		Verdict:            domain.Decide(*snap).Verdict,
		Draft:              snap.Draft,
		ChangesRequestedBy: []string{},
		NotesThrough:       &domain.NotesThrough{At: "2026-12-01T10:05:00Z", IDs: []string{"IC_mid"}},
	}
	changes, _ := domain.DetectChanges(baseline, *snap)
	if len(changes) != 1 || changes[0].ChangeKind() != "comments" {
		t.Fatalf("expected newly published review + inline comment to wake watch, got %+v", changes)
	}
	cc := changes[0].(domain.CommentsChange)
	if len(cc.Comments) != 2 {
		t.Fatalf("expected 2 comments (review summary + inline comment), got %+v", cc.Comments)
	}
}

func TestCIAggregationRequiredOptionalAndMergeStatuses(t *testing.T) {
	cases := []struct {
		name          string
		overrides     map[string]any
		repoOverrides map[string]any
		wantStatus    string
		wantNilCI     bool
		wantHasCI     bool
		wantVerdict   domain.Verdict
		wantReasonSub string
	}{
		{
			name: "no workflows and no checks is READY project has no CI",
			overrides: map[string]any{
				"statusCheckRollup": nil,
				"baseRef":           nil,
				"reviewDecision":    nil,
			},
			repoOverrides: map[string]any{"workflows": nil},
			wantNilCI:     true,
			wantHasCI:     false,
			wantVerdict:   domain.VerdictReady,
			wantReasonSub: "project has no CI",
		},
		{
			name: "workflows exist but no checks yet is WAITING",
			overrides: map[string]any{
				"statusCheckRollup": nil,
			},
			wantNilCI:     true,
			wantHasCI:     true,
			wantVerdict:   domain.VerdictWaiting,
			wantReasonSub: "no CI for the head commit yet",
		},
		{
			name: "running check outranks already failed check until finished",
			overrides: map[string]any{
				"statusCheckRollup": map[string]any{
					"contexts": map[string]any{
						"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
						"nodes": []any{
							map[string]any{"__typename": "CheckRun", "databaseId": 10, "name": "fail", "status": "COMPLETED", "conclusion": "FAILURE", "completedAt": "2026-12-01T10:00:00Z"},
							map[string]any{"__typename": "CheckRun", "databaseId": 11, "name": "slow", "status": "IN_PROGRESS", "conclusion": nil, "completedAt": nil},
						},
					},
				},
			},
			wantStatus:    "running",
			wantHasCI:     true,
			wantVerdict:   domain.VerdictWaiting,
			wantReasonSub: "1 check(s) pending",
		},
		{
			name: "optional check failing while required checks pass is READY with optional noted",
			overrides: map[string]any{
				"mergeStateStatus": "UNSTABLE",
				"baseRef": map[string]any{
					"refUpdateRule": map[string]any{
						"requiredApprovingReviewCount": 1,
						"requiredStatusCheckContexts":  []string{"build"},
					},
				},
				"statusCheckRollup": map[string]any{
					"contexts": map[string]any{
						"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
						"nodes": []any{
							map[string]any{"__typename": "CheckRun", "databaseId": 10, "name": "build", "status": "COMPLETED", "conclusion": "SUCCESS", "completedAt": "2026-12-01T10:00:00Z", "isRequired": true},
							map[string]any{"__typename": "CheckRun", "databaseId": 11, "name": "codecov/patch", "status": "COMPLETED", "conclusion": "FAILURE", "completedAt": "2026-12-01T10:01:00Z", "isRequired": false},
						},
					},
				},
			},
			wantStatus:    "success",
			wantHasCI:     true,
			wantVerdict:   domain.VerdictReady,
			wantReasonSub: "1 optional failed",
		},
		{
			name: "BLOCKED with unstarted required checks surfaces missing required checks",
			overrides: map[string]any{
				"mergeStateStatus": "BLOCKED",
				"reviewDecision":   "APPROVED",
				"baseRef": map[string]any{
					"refUpdateRule": map[string]any{
						"requiredApprovingReviewCount": 1,
						"requiredStatusCheckContexts":  []string{"build (linux)", "build (macos)"},
					},
				},
				"statusCheckRollup": map[string]any{
					"contexts": map[string]any{
						"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
						"nodes": []any{
							map[string]any{"__typename": "CheckRun", "databaseId": 12, "name": "labeler", "status": "COMPLETED", "conclusion": "SKIPPED", "completedAt": "2026-12-01T10:00:00Z", "isRequired": false},
						},
					},
				},
			},
			wantStatus:    "skipped",
			wantHasCI:     true,
			wantVerdict:   domain.VerdictNotMergeable,
			wantReasonSub: "missing required checks: build (linux), build (macos)",
		},
		{
			name: "optional check failing before any required check reports does not trigger CI_FAILED",
			overrides: map[string]any{
				"mergeStateStatus": "BLOCKED",
				"reviewDecision":   "APPROVED",
				"baseRef": map[string]any{
					"refUpdateRule": map[string]any{
						"requiredApprovingReviewCount": 1,
						"requiredStatusCheckContexts":  []string{"build (linux)"},
					},
				},
				"statusCheckRollup": map[string]any{
					"contexts": map[string]any{
						"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
						"nodes": []any{
							map[string]any{"__typename": "CheckRun", "databaseId": 13, "name": "codecov/patch", "status": "COMPLETED", "conclusion": "FAILURE", "completedAt": "2026-12-01T10:00:00Z", "isRequired": false},
						},
					},
				},
			},
			wantStatus:    "skipped",
			wantHasCI:     true,
			wantVerdict:   domain.VerdictNotMergeable,
			wantReasonSub: "missing required checks: build (linux)",
		},
		{
			name: "waiting deployment approval maps to manual",
			overrides: map[string]any{
				"statusCheckRollup": map[string]any{
					"contexts": map[string]any{
						"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
						"nodes": []any{
							map[string]any{"__typename": "CheckRun", "databaseId": 20, "name": "deploy", "status": "WAITING", "conclusion": nil},
						},
					},
				},
			},
			wantStatus:    "manual",
			wantHasCI:     true,
			wantVerdict:   domain.VerdictNotMergeable,
			wantReasonSub: "checks wait on manual approval",
		},
		{
			name: "canceled check run maps to canceled",
			overrides: map[string]any{
				"statusCheckRollup": map[string]any{
					"contexts": map[string]any{
						"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
						"nodes": []any{
							map[string]any{"__typename": "CheckRun", "databaseId": 30, "name": "ci", "status": "COMPLETED", "conclusion": "CANCELLED", "completedAt": "2026-12-01T10:00:00Z"},
						},
					},
				},
			},
			wantStatus:    "canceled",
			wantHasCI:     true,
			wantVerdict:   domain.VerdictCIFailed,
			wantReasonSub: "checks canceled",
		},
		{
			name: "legacy status context failure names failing context",
			overrides: map[string]any{
				"statusCheckRollup": map[string]any{
					"contexts": map[string]any{
						"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
						"nodes": []any{
							map[string]any{"__typename": "StatusContext", "context": "jenkins", "state": "FAILURE", "createdAt": "2026-12-01T10:00:00Z"},
						},
					},
				},
			},
			wantStatus:    "failed",
			wantHasCI:     true,
			wantVerdict:   domain.VerdictCIFailed,
			wantReasonSub: "1 check(s) failed: jenkins",
		},
		{
			name:          "CONFLICTING maps to CONFLICTS",
			overrides:     map[string]any{"mergeable": "CONFLICTING", "mergeStateStatus": "DIRTY"},
			wantStatus:    "success",
			wantHasCI:     true,
			wantVerdict:   domain.VerdictConflicts,
			wantReasonSub: "merge conflicts",
		},
		{
			name:          "UNKNOWN mergeability maps to WAITING checking",
			overrides:     map[string]any{"mergeable": "UNKNOWN", "mergeStateStatus": "UNKNOWN"},
			wantStatus:    "success",
			wantHasCI:     true,
			wantVerdict:   domain.VerdictWaiting,
			wantReasonSub: "merge status checking",
		},
		{
			name:          "BEHIND maps to NOT_MERGEABLE branch behind target",
			overrides:     map[string]any{"mergeStateStatus": "BEHIND"},
			wantStatus:    "success",
			wantHasCI:     true,
			wantVerdict:   domain.VerdictNotMergeable,
			wantReasonSub: "branch is behind target branch",
		},
		{
			name: "BLOCKED with CHANGES_REQUESTED names reviewer",
			overrides: map[string]any{
				"mergeStateStatus": "BLOCKED",
				"reviewDecision":   "CHANGES_REQUESTED",
				"latestOpinionatedReviews": map[string]any{
					"nodes": []any{map[string]any{"state": "CHANGES_REQUESTED", "author": map[string]any{"login": "carol"}}},
				},
			},
			wantStatus:    "success",
			wantHasCI:     true,
			wantVerdict:   domain.VerdictNotMergeable,
			wantReasonSub: "changes requested by carol",
		},
		{
			name:          "MERGED maps to MERGED_OR_CLOSED",
			overrides:     map[string]any{"state": "MERGED"},
			wantStatus:    "success",
			wantHasCI:     true,
			wantVerdict:   domain.VerdictMergedOrClosed,
			wantReasonSub: "merged",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(makePRPayload(tc.overrides, tc.repoOverrides))
			}))
			defer srv.Close()

			snap, err := NewForge(NewClient(StaticTokenProvider{Token: Token{Value: "tok"}}, WithBaseURL(srv.URL))).
				Read(context.Background(), testRef(t), mr.ReadOptions{})
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if snap.ProjectHasCI != tc.wantHasCI {
				t.Fatalf("ProjectHasCI = %v, want %v", snap.ProjectHasCI, tc.wantHasCI)
			}
			if tc.wantNilCI {
				if snap.CI != nil {
					t.Fatalf("expected nil CI, got %+v", snap.CI)
				}
			} else {
				if snap.CI == nil {
					t.Fatal("expected non-nil CI")
				}
				if snap.CI.Status != tc.wantStatus {
					t.Fatalf("CI status = %q, want %q", snap.CI.Status, tc.wantStatus)
				}
				if tc.wantStatus == "running" && snap.CI.FinishedAt != nil {
					t.Fatalf("running CI must have nil FinishedAt, got %v", *snap.CI.FinishedAt)
				}
			}
			mv := domain.Decide(*snap)
			if mv.Verdict != tc.wantVerdict || !strings.Contains(mv.Reason, tc.wantReasonSub) {
				t.Fatalf("Decide = %+v, want verdict=%s reason containing %q", mv, tc.wantVerdict, tc.wantReasonSub)
			}
		})
	}
}

func TestForgeErrorMappingParity(t *testing.T) {
	t.Run("empty token fails fast with zero network calls", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
		}))
		defer srv.Close()

		_, err := NewForge(NewClient(StaticTokenProvider{}, WithBaseURL(srv.URL))).
			Read(context.Background(), testRef(t), mr.ReadOptions{})
		var mrErr *domain.MrError
		if !errors.As(err, &mrErr) || mrErr.Code != domain.ErrForgeUnavailable {
			t.Fatalf("got %v, want FORGE_UNAVAILABLE", err)
		}
		if calls.Load() != 0 {
			t.Fatalf("expected 0 HTTP calls, got %d", calls.Load())
		}
	})

	cases := []struct {
		name          string
		status        int
		body          any
		wantCode      domain.ErrorCode
		wantSubstring string
	}{
		{
			name:          "HTTP 401 is FORGE_UNAVAILABLE with gh login hint",
			status:        http.StatusUnauthorized,
			body:          map[string]any{"message": "Bad credentials"},
			wantCode:      domain.ErrForgeUnavailable,
			wantSubstring: "gh auth login --hostname github.com",
		},
		{
			name:     "HTTP 404 is NOT_FOUND",
			status:   http.StatusNotFound,
			body:     map[string]any{"message": "Not Found"},
			wantCode: domain.ErrNotFound,
		},
		{
			name:   "GraphQL NOT_FOUND error is NOT_FOUND",
			status: http.StatusOK,
			body: map[string]any{
				"data":   map[string]any{"viewer": map[string]any{"login": "alice"}, "repository": map[string]any{"pullRequest": nil}},
				"errors": []any{map[string]any{"type": "NOT_FOUND", "message": "Could not resolve to a PullRequest with the number of 42."}},
			},
			wantCode:      domain.ErrNotFound,
			wantSubstring: "octocat/hello-world#42",
		},
		{
			name:   "GraphQL FORBIDDEN error is FORGE_ERROR with verbatim message",
			status: http.StatusOK,
			body: map[string]any{
				"data":   nil,
				"errors": []any{map[string]any{"type": "FORBIDDEN", "message": "Resource not accessible by integration"}},
			},
			wantCode:      domain.ErrForgeError,
			wantSubstring: "Resource not accessible by integration",
		},
		{
			name:   "viewer null is FORGE_UNAVAILABLE",
			status: http.StatusOK,
			body: map[string]any{
				"data": map[string]any{"viewer": nil, "repository": nil},
			},
			wantCode:      domain.ErrForgeUnavailable,
			wantSubstring: "GITHUB_TOKEN",
		},
		{
			name:          "empty headRefOid fails fast before pagination",
			status:        http.StatusOK,
			body:          makePRPayload(map[string]any{"headRefOid": "", "reviewThreads": map[string]any{"pageInfo": map[string]any{"hasNextPage": true, "endCursor": "c1"}, "nodes": []any{}}}, nil),
			wantCode:      domain.ErrForgeError,
			wantSubstring: "no head commit for octocat/hello-world#42",
		},
		{
			name:     "HTTP 502 is FORGE_ERROR",
			status:   http.StatusBadGateway,
			body:     map[string]any{"message": "bad gateway"},
			wantCode: domain.ErrForgeError,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_ = json.NewEncoder(w).Encode(tc.body)
			}))
			defer srv.Close()

			_, err := NewForge(NewClient(StaticTokenProvider{Token: Token{Value: "tok"}}, WithBaseURL(srv.URL))).
				Read(context.Background(), testRef(t), mr.ReadOptions{})
			var mrErr *domain.MrError
			if !errors.As(err, &mrErr) || mrErr.Code != tc.wantCode {
				t.Fatalf("got %v, want %s", err, tc.wantCode)
			}
			if tc.wantSubstring != "" && !strings.Contains(mrErr.Message, tc.wantSubstring) {
				t.Fatalf("error message %q missing %q", mrErr.Message, tc.wantSubstring)
			}
			if calls.Load() != 1 {
				t.Fatalf("expected 1 HTTP call, got %d", calls.Load())
			}
		})
	}
}

func TestParallelPaginationAndPerThreadComments(t *testing.T) {
	// Barrier proves comments, reviews, reviewThreads, and checks paginate concurrently.
	var (
		mu             sync.Mutex
		arrived        = 0
		allReady       = make(chan struct{})
		allParallelHit atomic.Bool
	)
	waitBarrier := func() {
		mu.Lock()
		arrived++
		if arrived == 4 {
			close(allReady)
		}
		mu.Unlock()
		select {
		case <-allReady:
			allParallelHit.Store(true)
		case <-time.After(2 * time.Second):
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlReqPayload
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")

		switch {
		case strings.Contains(req.Query, "comments(last: 100, before: $before)"):
			waitBarrier()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"repository": map[string]any{
						"pullRequest": map[string]any{
							"comments": map[string]any{
								"pageInfo": map[string]any{"hasPreviousPage": false, "startCursor": nil},
								"nodes": []any{
									map[string]any{"id": "IC_old", "body": "old comment", "createdAt": "2026-12-01T08:00:00Z", "lastEditedAt": nil, "url": testPR + "#ic-old", "author": map[string]any{"login": "bob"}},
								},
							},
						},
					},
				},
			})

		case strings.Contains(req.Query, "reviews(last: 100, before: $before)"):
			waitBarrier()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"repository": map[string]any{
						"pullRequest": map[string]any{
							"reviews": map[string]any{
								"pageInfo": map[string]any{"hasPreviousPage": false, "startCursor": nil},
								"nodes": []any{
									map[string]any{"id": "PRR_old", "state": "COMMENTED", "body": "old review", "submittedAt": "2026-12-01T08:05:00Z", "createdAt": "2026-12-01T08:05:00Z", "lastEditedAt": nil, "url": testPR + "#prr-old", "author": map[string]any{"login": "carol"}},
								},
							},
						},
					},
				},
			})

		case strings.Contains(req.Query, "reviewThreads(first: 100, after: $after)"):
			waitBarrier()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"repository": map[string]any{
						"pullRequest": map[string]any{
							"reviewThreads": map[string]any{
								"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
								"nodes": []any{
									map[string]any{
										"id": "PRRT_p2", "isResolved": false, "path": "b.go",
										"comments": map[string]any{
											"pageInfo": map[string]any{"hasNextPage": true, "endCursor": "tc1"},
											"nodes": []any{
												map[string]any{"id": "PRRC_t2_1", "state": "SUBMITTED", "body": "thread 2 first", "createdAt": "2026-12-01T09:00:00Z", "lastEditedAt": nil, "url": testPR + "#r21", "path": "b.go", "author": map[string]any{"login": "bob"}},
											},
										},
									},
								},
							},
						},
					},
				},
			})

		case strings.Contains(req.Query, "contexts(first: 100, after: $after)"):
			waitBarrier()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"repository": map[string]any{
						"pullRequest": map[string]any{
							"statusCheckRollup": map[string]any{
								"contexts": map[string]any{
									"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
									"nodes": []any{
										map[string]any{"__typename": "CheckRun", "databaseId": 502, "name": "page2-fail", "status": "COMPLETED", "conclusion": "FAILURE", "completedAt": "2026-12-01T10:10:00Z", "detailsUrl": "https://github.com/octocat/hello-world/runs/502"},
									},
								},
							},
						},
					},
				},
			})

		case strings.Contains(req.Query, "node(id: $id)"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"node": map[string]any{
						"comments": map[string]any{
							"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
							"nodes": []any{
								map[string]any{"id": "PRRC_t2_2", "state": "SUBMITTED", "body": "thread 2 reply", "createdAt": "2026-12-01T09:10:00Z", "lastEditedAt": nil, "url": testPR + "#r22", "path": "b.go", "author": map[string]any{"login": "alice"}},
							},
						},
					},
				},
			})

		default:
			_ = json.NewEncoder(w).Encode(makePRPayload(map[string]any{
				"statusCheckRollup": map[string]any{
					"state": "FAILURE",
					"contexts": map[string]any{
						"pageInfo": map[string]any{"hasNextPage": true, "endCursor": "chk1"},
						"nodes": []any{
							map[string]any{"__typename": "CheckRun", "databaseId": 501, "name": "page1-ok", "status": "COMPLETED", "conclusion": "SUCCESS", "completedAt": "2026-12-01T10:00:00Z"},
						},
					},
				},
				"comments": map[string]any{
					"pageInfo": map[string]any{"hasPreviousPage": true, "startCursor": "c1"},
					"nodes": []any{
						map[string]any{"id": "IC_new", "body": "new comment", "createdAt": "2026-12-01T10:00:00Z", "lastEditedAt": nil, "url": testPR + "#ic-new", "author": map[string]any{"login": "bob"}},
					},
				},
				"reviews": map[string]any{
					"pageInfo": map[string]any{"hasPreviousPage": true, "startCursor": "r1"},
					"nodes": []any{
						map[string]any{"id": "PRR_new", "state": "COMMENTED", "body": "new review", "submittedAt": "2026-12-01T10:01:00Z", "createdAt": "2026-12-01T10:01:00Z", "lastEditedAt": nil, "url": testPR + "#prr-new", "author": map[string]any{"login": "carol"}},
					},
				},
				"reviewThreads": map[string]any{
					"pageInfo": map[string]any{"hasNextPage": true, "endCursor": "t1"},
					"nodes": []any{
						map[string]any{
							"id": "PRRT_p1", "isResolved": false, "path": "a.go",
							"comments": map[string]any{
								"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
								"nodes": []any{
									map[string]any{"id": "PRRC_t1", "state": "SUBMITTED", "body": "thread 1", "createdAt": "2026-12-01T08:30:00Z", "lastEditedAt": nil, "url": testPR + "#r1", "path": "a.go", "author": map[string]any{"login": "bob"}},
								},
							},
						},
					},
				},
			}, nil))
		}
	}))
	defer srv.Close()

	snap, err := NewForge(NewClient(StaticTokenProvider{Token: Token{Value: "tok"}}, WithBaseURL(srv.URL))).
		Read(context.Background(), testRef(t), mr.ReadOptions{NotesAfter: "2026-12-01T09:00:00Z"})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !allParallelHit.Load() {
		t.Fatal("expected comments, reviews, reviewThreads, and checks to paginate concurrently")
	}
	if snap.CI == nil || snap.CI.Status != "failed" || len(snap.CI.Failed) != 1 || snap.CI.Failed[0].Name != "page2-fail" {
		t.Fatalf("unexpected paginated CI: %+v", snap.CI)
	}
	if len(snap.UnresolvedThreads) != 2 {
		t.Fatalf("expected 2 unresolved threads across pages, got %+v", snap.UnresolvedThreads)
	}
	wantNoteIDs := []string{"IC_old", "PRR_old", "PRRC_t1", "PRRC_t2_1", "PRRC_t2_2", "IC_new", "PRR_new"}
	gotNoteIDs := make([]string, len(snap.Notes))
	for i, n := range snap.Notes {
		gotNoteIDs[i] = n.ID
	}
	if !slices.Equal(gotNoteIDs, wantNoteIDs) {
		t.Fatalf("paginated notes = %v, want %v", gotNoteIDs, wantNoteIDs)
	}
}
