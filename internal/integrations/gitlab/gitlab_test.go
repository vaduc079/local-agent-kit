package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaduc079/local-agent-kit/internal/mr"
	"github.com/vaduc079/local-agent-kit/internal/mr/domain"
	"github.com/vaduc079/local-agent-kit/internal/shared"
)

func testRef(t *testing.T) domain.MrRef {
	t.Helper()
	ref, err := domain.ParseMrRef("https://gitlab.com/group/sub/project/-/merge_requests/7")
	if err != nil {
		t.Fatalf("ParseMrRef: %v", err)
	}
	return ref
}

func TestLRU(t *testing.T) {
	c := NewLRU[string, int](2)
	c.Set("a", 1)
	c.Set("b", 2)
	if v, ok := c.Get("a"); !ok || v != 1 {
		t.Fatalf("expected a=1, got %d %v", v, ok)
	}
	// 'a' is now MRU, so 'b' should be evicted when 'c' is added.
	c.Set("c", 3)
	if _, ok := c.Get("b"); ok {
		t.Fatal("expected b evicted")
	}
	if v, ok := c.Get("a"); !ok || v != 1 {
		t.Fatalf("expected a retained, got %d %v", v, ok)
	}
	if c.Len() != 2 {
		t.Fatalf("expected len 2, got %d", c.Len())
	}

	// Capacity 0 is a safe no-op.
	zero := NewLRU[string, int](0)
	zero.Set("x", 1)
	if _, ok := zero.Get("x"); ok || zero.Len() != 0 {
		t.Fatal("capacity 0 must not store entries")
	}
}

func TestTokenProviderPrecedenceAndZeroSpawns(t *testing.T) {
	t.Run("env precedence without spawning glab", func(t *testing.T) {
		var spawns atomic.Int32
		env := map[string]string{
			"GITLAB_TOKEN":        "pat-1",
			"GITLAB_ACCESS_TOKEN": "pat-2",
			"OAUTH_TOKEN":         "oauth-3",
		}
		p := NewDefaultTokenProvider(func(k string) string { return env[k] })
		p.runGlabStatus = func(context.Context) (string, error) {
			spawns.Add(1)
			return "Token: from-glab", nil
		}
		tok, err := p.Resolve(context.Background())
		if err != nil || tok.Value != "pat-1" {
			t.Fatalf("got %+v err=%v", tok, err)
		}
		if spawns.Load() != 0 {
			t.Fatalf("expected 0 glab spawns, got %d", spawns.Load())
		}

		// Second precedence: GITLAB_ACCESS_TOKEN
		delete(env, "GITLAB_TOKEN")
		p2 := NewDefaultTokenProvider(func(k string) string { return env[k] })
		p2.runGlabStatus = func(context.Context) (string, error) {
			spawns.Add(1)
			return "", nil
		}
		tok2, _ := p2.Resolve(context.Background())
		if tok2.Value != "pat-2" {
			t.Fatalf("got %+v", tok2)
		}

		// Third precedence: OAUTH_TOKEN
		delete(env, "GITLAB_ACCESS_TOKEN")
		p3 := NewDefaultTokenProvider(func(k string) string { return env[k] })
		p3.runGlabStatus = func(context.Context) (string, error) {
			spawns.Add(1)
			return "", nil
		}
		tok3, _ := p3.Resolve(context.Background())
		if tok3.Value != "oauth-3" {
			t.Fatalf("got %+v", tok3)
		}
		if spawns.Load() != 0 {
			t.Fatalf("expected 0 glab spawns across env checks, got %d", spawns.Load())
		}
	})

	t.Run("config.yml parsing with zero glab spawns", func(t *testing.T) {
		var spawns atomic.Int32
		cfgYAML := `git_protocol: ssh
hosts:
    other.example.com:
        token: wrong-host-token
    gitlab.com:
        token: "glpat-from-yaml" # inline comment
        is_oauth2: true
        user: alice
`
		env := map[string]string{
			"XDG_CONFIG_HOME": "/fake/xdg",
		}
		p := NewDefaultTokenProvider(func(k string) string { return env[k] })
		p.readFile = func(path string) ([]byte, error) {
			if path == "/fake/xdg/glab-cli/config.yml" {
				return []byte(cfgYAML), nil
			}
			return nil, errors.New("not found")
		}
		p.runGlabStatus = func(context.Context) (string, error) {
			spawns.Add(1)
			return "", nil
		}

		tok, err := p.Resolve(context.Background())
		if err != nil || tok.Value != "glpat-from-yaml" {
			t.Fatalf("got %+v err=%v", tok, err)
		}
		if spawns.Load() != 0 {
			t.Fatalf("expected 0 glab spawns when config.yml has token, got %d", spawns.Load())
		}
	})

	t.Run("glab fallback cached to at most one spawn", func(t *testing.T) {
		var spawns atomic.Int32
		p := NewDefaultTokenProvider(func(string) string { return "" })
		p.readFile = func(string) ([]byte, error) { return nil, errors.New("no file") }
		p.runGlabRefresh = func(context.Context) error { return errors.New("refresh unavailable") }
		p.runGlabStatus = func(context.Context) (string, error) {
			spawns.Add(1)
			return "gitlab.com\n  ✓ Logged in to gitlab.com as alice\n  ✓ Token: glpat-fallback-123\n", nil
		}

		for range 3 {
			tok, err := p.Resolve(context.Background())
			if err != nil || tok.Value != "glpat-fallback-123" {
				t.Fatalf("got %+v err=%v", tok, err)
			}
		}
		if spawns.Load() != 1 {
			t.Fatalf("expected exactly 1 cached glab spawn, got %d", spawns.Load())
		}
	})

	t.Run("empty token is NOT cached permanently and Invalidate refreshes after 401", func(t *testing.T) {
		var tokenValue atomic.Value
		tokenValue.Store("")
		var spawns atomic.Int32

		p := NewDefaultTokenProvider(func(string) string { return "" })
		p.readFile = func(string) ([]byte, error) { return nil, errors.New("no file") }
		p.runGlabRefresh = func(context.Context) error { return errors.New("refresh unavailable") }
		p.runGlabStatus = func(context.Context) (string, error) {
			spawns.Add(1)
			v := tokenValue.Load().(string)
			if v == "" {
				return "gitlab.com\n  x Not logged in\n", errors.New("exit 1")
			}
			return "gitlab.com\n  ✓ Token: " + v + "\n", nil
		}

		// First attempt before login returns empty and must NOT cache.
		tok1, err := p.Resolve(context.Background())
		if err != nil || tok1.Value != "" {
			t.Fatalf("expected empty token before login, got %+v err=%v", tok1, err)
		}
		// User logs in -> next Resolve picks up the new token immediately.
		tokenValue.Store("oauth-stale")
		tok2, err := p.Resolve(context.Background())
		if err != nil || tok2.Value != "oauth-stale" {
			t.Fatalf("expected oauth-stale after login, got %+v err=%v", tok2, err)
		}
		if spawns.Load() != 2 {
			t.Fatalf("expected 2 spawns (unlogged + logged in), got %d", spawns.Load())
		}

		// Simulate HTTP 401 on Client -> invalidates cache so refreshed token succeeds on next call.
		tokenValue.Store("oauth-fresh")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Header.Get("Authorization") != "Bearer oauth-fresh" {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": "401 Unauthorized"})
				return
			}
			_ = json.NewEncoder(w).Encode(makeMRPayload(nil))
		}))
		defer srv.Close()

		forge := NewForge(NewClient(p, WithBaseURL(srv.URL)))
		_, err = forge.Read(context.Background(), testRef(t), mr.ReadOptions{})
		var mrErr *domain.MrError
		if !errors.As(err, &mrErr) || mrErr.Code != domain.ErrForgeUnavailable {
			t.Fatalf("expected FORGE_UNAVAILABLE on 401, got %v", err)
		}
		// Next call re-resolves token (oauth-fresh) and succeeds!
		snap, err := forge.Read(context.Background(), testRef(t), mr.ReadOptions{})
		if err != nil || snap == nil || snap.Head != testHead {
			t.Fatalf("expected recovery after 401 invalidation, got snap=%+v err=%v", snap, err)
		}
	})
}

func TestParseGlabAuthStatusToken(t *testing.T) {
	cases := []struct {
		name   string
		output string
		want   string
		wantOK bool
	}{
		{
			name:   "classic token line with checkmark",
			output: "gitlab.com\n  ✓ Logged in to gitlab.com as alice\n  ✓ Token: glpat-classic-123\n",
			want:   "glpat-classic-123",
			wantOK: true,
		},
		{
			name:   "plain token line",
			output: "Token: glpat-plain-123",
			want:   "glpat-plain-123",
			wantOK: true,
		},
		{
			name:   "glab 1.140.0 macOS keyring line",
			output: "  ✓ Token found in operating system keyring: glpat-keyring-123\n",
			want:   "glpat-keyring-123",
			wantOK: true,
		},
		{
			name: "glab 1.140.0 full multi-line status output",
			output: strings.Join([]string{
				"gitlab.com",
				"  ✓ Logged in to gitlab.com as alice (/Users/alice/Library/Application Support/glab-cli/config.yml)",
				"  ✓ Git operations for gitlab.com configured to use ssh protocol.",
				"  ✓ API calls for gitlab.com are made over https protocol.",
				"  ✓ REST API Endpoint: https://gitlab.com/api/v4/",
				"  ✓ GraphQL Endpoint: https://gitlab.com/api/graphql/",
				"  ✓ Token found in operating system keyring: glpat-full-456",
			}, "\n"),
			want:   "glpat-full-456",
			wantOK: true,
		},
		{
			name:   "token found without location",
			output: "  ✓ Token found: glpat-found-789\n",
			want:   "glpat-found-789",
			wantOK: true,
		},
		{
			name:   "token found in unix config path",
			output: "  ✓ Token found in /Users/alice/Library/Application Support/glab-cli/config.yml: glpat-unix-cfg\n",
			want:   "glpat-unix-cfg",
			wantOK: true,
		},
		{
			name:   "empty token value rejected",
			output: "  ✓ Token:   \n  ✓ Token found in operating system keyring: \n",
			wantOK: false,
		},
		{
			name:   "redacted token rejected",
			output: "  ✓ Token: <redacted>\n  ✓ Token found in operating system keyring: <redacted>\n",
			wantOK: false,
		},
		{
			name:   "asterisk redacted token rejected",
			output: "  ✓ Token: **************************\n  ✓ Token found in operating system keyring: **************************\n",
			wantOK: false,
		},
		{
			name:   "not found token rejected",
			output: "  ✓ Token: not found\n  ✓ Token found: not set\n  x No token found\n  x No token found: run glab auth login\n",
			wantOK: false,
		},
		{
			name: "unrelated lines not matched",
			output: strings.Join([]string{
				"gitlab.com",
				"  ✓ Logged in to gitlab.com as alice",
				"  ✓ REST API Endpoint: https://gitlab.com/api/v4/",
				"  ✓ GraphQL Endpoint: https://gitlab.com/api/graphql/",
				"  x Token invalid: expired",
			}, "\n"),
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseGlabAuthStatusToken(tc.output)
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("parseGlabAuthStatusToken() = (%q, %v), want (%q, %v)", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestConfigPathsIncludesUserConfigDir(t *testing.T) {
	ucd, err := os.UserConfigDir()
	if err != nil || ucd == "" {
		t.Skipf("os.UserConfigDir unavailable: %v", err)
	}
	wantUCDPath := filepath.Join(ucd, "glab-cli", "config.yml")
	fakeHomePath := filepath.Join("/fake/home", ".config", "glab-cli", "config.yml")

	p := NewDefaultTokenProvider(func(k string) string {
		if k == "HOME" {
			return "/fake/home"
		}
		return ""
	})
	paths := p.configPaths()
	ucdIdx := slices.Index(paths, wantUCDPath)
	homeIdx := slices.Index(paths, fakeHomePath)
	if ucdIdx == -1 {
		t.Fatalf("configPaths() = %v, missing UserConfigDir path %q", paths, wantUCDPath)
	}
	if homeIdx == -1 || ucdIdx >= homeIdx {
		t.Fatalf("expected UserConfigDir path before HOME/.config in %v", paths)
	}
}

func TestConfigPathsOrderAndDeduplication(t *testing.T) {
	t.Run("full precedence order", func(t *testing.T) {
		env := map[string]string{
			"GLAB_CONFIG_DIR": "/custom/glab",
			"XDG_CONFIG_HOME": "/custom/xdg",
			"HOME":            "/Users/alice",
		}
		p := NewDefaultTokenProvider(func(k string) string { return env[k] })
		p.userConfigDir = func() (string, error) {
			return "/Users/alice/Library/Application Support", nil
		}

		got := p.configPaths()
		want := []string{
			filepath.Join("/custom/glab", "config.yml"),
			filepath.Join("/custom/xdg", "glab-cli", "config.yml"),
			filepath.Join("/Users/alice/Library/Application Support", "glab-cli", "config.yml"),
			filepath.Join("/Users/alice", ".config", "glab-cli", "config.yml"),
		}
		if !slices.Equal(got, want) {
			t.Fatalf("configPaths() = %v, want %v", got, want)
		}
	})

	t.Run("deduplicates identical paths across env and UserConfigDir", func(t *testing.T) {
		env := map[string]string{
			"GLAB_CONFIG_DIR": "/home/alice/.config/glab-cli/",
			"XDG_CONFIG_HOME": "/home/alice/.config",
			"HOME":            "/home/alice",
		}
		p := NewDefaultTokenProvider(func(k string) string { return env[k] })
		p.userConfigDir = func() (string, error) {
			return "/home/alice/.config", nil
		}

		var probed []string
		p.readFile = func(path string) ([]byte, error) {
			probed = append(probed, path)
			return nil, errors.New("not found")
		}
		p.runGlabStatus = func(context.Context) (string, error) { return "", errors.New("no glab") }

		_, _ = p.Resolve(context.Background())
		want := []string{filepath.Join("/home/alice/.config", "glab-cli", "config.yml")}
		if !slices.Equal(probed, want) {
			t.Fatalf("probed paths = %v, want single deduplicated %v", probed, want)
		}
	})

	t.Run("reads macOS Application Support config with zero glab spawns", func(t *testing.T) {
		var spawns atomic.Int32
		env := map[string]string{"HOME": "/Users/alice"}
		p := NewDefaultTokenProvider(func(k string) string { return env[k] })
		p.userConfigDir = func() (string, error) {
			return "/Users/alice/Library/Application Support", nil
		}
		macConfigPath := filepath.Join("/Users/alice/Library/Application Support", "glab-cli", "config.yml")
		p.readFile = func(path string) ([]byte, error) {
			if path == macConfigPath {
				return []byte("hosts:\n  gitlab.com:\n    token: glpat-macos-cfg\n"), nil
			}
			return nil, errors.New("not found")
		}
		p.runGlabStatus = func(context.Context) (string, error) {
			spawns.Add(1)
			return "", nil
		}

		tok, err := p.Resolve(context.Background())
		if err != nil || tok.Value != "glpat-macos-cfg" {
			t.Fatalf("got %+v err=%v", tok, err)
		}
		if spawns.Load() != 0 {
			t.Fatalf("expected 0 glab spawns, got %d", spawns.Load())
		}
	})

	t.Run("userConfigDir error falls through to HOME/.config", func(t *testing.T) {
		env := map[string]string{"HOME": "/Users/alice"}
		p := NewDefaultTokenProvider(func(k string) string { return env[k] })
		p.userConfigDir = func() (string, error) {
			return "", errors.New("unavailable")
		}
		got := p.configPaths()
		want := []string{filepath.Join("/Users/alice", ".config", "glab-cli", "config.yml")}
		if !slices.Equal(got, want) {
			t.Fatalf("configPaths() = %v, want %v", got, want)
		}
	})

	t.Run("glab keyring fallback cached to one spawn", func(t *testing.T) {
		var spawns atomic.Int32
		p := NewDefaultTokenProvider(func(string) string { return "" })
		p.userConfigDir = func() (string, error) { return "", errors.New("none") }
		p.readFile = func(string) ([]byte, error) { return nil, errors.New("no file") }
		p.runGlabStatus = func(context.Context) (string, error) {
			spawns.Add(1)
			return "gitlab.com\n  ✓ Logged in to gitlab.com as alice\n  ✓ Token found in operating system keyring: glpat-keychain-999\n", nil
		}

		for range 2 {
			tok, err := p.Resolve(context.Background())
			if err != nil || tok.Value != "glpat-keychain-999" {
				t.Fatalf("got %+v err=%v", tok, err)
			}
		}
		if spawns.Load() != 1 {
			t.Fatalf("expected 1 cached glab spawn, got %d", spawns.Load())
		}
	})
}

func TestDefaultClientTransportProxyAndTimeout(t *testing.T) {
	c := NewClient(StaticTokenProvider{Token: Token{Value: "tok"}})
	if c.http.Timeout != 60*time.Second {
		t.Fatalf("Timeout = %v, want 60s", c.http.Timeout)
	}
	tr, ok := c.http.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("Transport type = %T, want *http.Transport", c.http.Transport)
	}
	if tr.Proxy == nil {
		t.Fatal("expected Proxy (http.ProxyFromEnvironment) to be preserved on cloned DefaultTransport")
	}
	if tr.DialContext == nil {
		t.Fatal("expected DialContext to be preserved on cloned DefaultTransport")
	}
}

const (
	testHead = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testWeb  = "https://gitlab.com/group/sub/project"
)

type gqlReqPayload struct {
	Query     string            `json:"query"`
	Variables map[string]string `json:"variables"`
}

func makeMRPayload(overrides map[string]any) map[string]any {
	mrObj := map[string]any{
		"state":               "opened",
		"draft":               false,
		"detailedMergeStatus": "NOT_APPROVED",
		"conflicts":           false,
		"diffHeadSha":         testHead,
		"approved":            false,
		"approvalsLeft":       1,
		"approvedBy":          map[string]any{"nodes": []any{}},
		"headPipeline": map[string]any{
			"id":         "gid://gitlab/Ci::Pipeline/100",
			"status":     "SUCCESS",
			"sha":        testHead,
			"ref":        "feature",
			"path":       "/group/sub/project/-/pipelines/100",
			"finishedAt": nil,
			"jobs":       map[string]any{"nodes": []any{}},
		},
		"pipelines":   map[string]any{"nodes": []any{}},
		"notes":       map[string]any{"pageInfo": map[string]any{"hasPreviousPage": false, "startCursor": nil}, "nodes": []any{}},
		"discussions": map[string]any{"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil}, "nodes": []any{}},
	}
	for k, v := range overrides {
		mrObj[k] = v
	}
	return map[string]any{
		"data": map[string]any{
			"currentUser": map[string]any{"username": "alice"},
			"project": map[string]any{
				"pipelines":    map[string]any{"nodes": []any{map[string]any{"id": "gid://gitlab/Ci::Pipeline/1"}}},
				"mergeRequest": mrObj,
			},
		},
	}
}

func TestForgeFullSnapshotMappingAndHTTP2(t *testing.T) {
	var seenProto atomic.Value
	var seenAuth atomic.Value
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenProto.Store(r.Proto)
		seenAuth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")

		payload := makeMRPayload(map[string]any{
			"draft":         true,
			"approved":      true,
			"approvalsLeft": nil,
			"approvedBy":    map[string]any{"nodes": []any{map[string]any{"username": "bob"}}},
			"reviewers": map[string]any{
				"nodes": []any{
					map[string]any{"username": "bob", "mergeRequestInteraction": map[string]any{"reviewState": "APPROVED"}},
					map[string]any{"username": "carol", "mergeRequestInteraction": map[string]any{"reviewState": "REQUESTED_CHANGES"}},
				},
			},
			"headPipeline": map[string]any{
				"id":         "gid://gitlab/Ci::Pipeline/100",
				"status":     "FAILED",
				"sha":        testHead,
				"ref":        "feature",
				"path":       "/group/sub/project/-/pipelines/100",
				"finishedAt": "2026-11-01T09:00:00Z",
				"jobs": map[string]any{
					"nodes": []any{
						map[string]any{"name": "lint", "status": "FAILED", "kind": "BUILD", "allowFailure": true, "webPath": "/group/sub/project/-/jobs/lint", "downstreamPipeline": nil},
						map[string]any{"name": "unit", "status": "FAILED", "kind": "BUILD", "allowFailure": false, "webPath": "/group/sub/project/-/jobs/unit", "downstreamPipeline": nil},
						map[string]any{"name": "deploy", "status": "MANUAL", "kind": "BRIDGE", "allowFailure": false, "webPath": nil, "downstreamPipeline": nil},
						map[string]any{"name": "e2e", "status": "FAILED", "kind": "BRIDGE", "allowFailure": false, "webPath": nil, "downstreamPipeline": map[string]any{"status": "FAILED"}},
					},
				},
			},
			"notes": map[string]any{
				"pageInfo": map[string]any{"hasPreviousPage": false, "startCursor": nil},
				"nodes": []any{
					map[string]any{"id": "gid://gitlab/Note/1", "system": true, "body": "added 1 commit", "createdAt": "2026-11-01T10:00:00Z", "lastEditedAt": "2026-11-01T10:00:00Z", "resolvedAt": nil, "url": testWeb + "/-/merge_requests/7#note_1", "author": map[string]any{"username": "alice"}, "position": nil, "discussion": nil},
					map[string]any{"id": "gid://gitlab/Note/2", "system": false, "body": "note 2", "createdAt": "2026-11-01T11:00:00Z", "lastEditedAt": "2026-11-01T12:00:00Z", "resolvedAt": "2026-11-01T12:00:00Z", "url": testWeb + "/-/merge_requests/7#note_2", "author": map[string]any{"username": "alice"}, "position": map[string]any{"filePath": "src/a.ts"}, "discussion": map[string]any{"resolvable": true, "resolved": true}},
					map[string]any{"id": "gid://gitlab/Note/3", "system": false, "body": "note 3", "createdAt": "2026-11-01T13:00:00Z", "lastEditedAt": "2026-11-01T13:00:00Z", "resolvedAt": nil, "url": testWeb + "/-/merge_requests/7#note_3", "author": map[string]any{"username": "bob"}, "position": nil, "discussion": map[string]any{"resolvable": true, "resolved": false}},
				},
			},
			"discussions": map[string]any{
				"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
				"nodes": []any{
					map[string]any{"resolvable": true, "resolved": true, "notes": map[string]any{"nodes": []any{map[string]any{"body": "done", "url": testWeb + "#2", "author": map[string]any{"username": "alice"}, "position": nil}}}},
					map[string]any{"resolvable": true, "resolved": false, "notes": map[string]any{"nodes": []any{map[string]any{"body": "please fix", "url": testWeb + "#3", "author": map[string]any{"username": "bob"}, "position": map[string]any{"filePath": "src/b.ts", "newLine": 42, "oldLine": nil}}}}},
					map[string]any{"resolvable": false, "resolved": false, "notes": map[string]any{"nodes": []any{map[string]any{"body": "fyi", "url": testWeb + "#4", "author": nil, "position": nil}}}},
				},
			},
		})
		_ = json.NewEncoder(w).Encode(payload)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	client := NewClient(
		StaticTokenProvider{Token: Token{Value: "glpat-secret"}},
		WithBaseURL(srv.URL),
		WithHTTPClient(srv.Client()),
	)
	forge := NewForge(client)

	snap, err := forge.Read(context.Background(), testRef(t), mr.ReadOptions{})
	if err != nil {
		t.Fatalf("Read error: %v", err)
	}
	if seenProto.Load() != "HTTP/2.0" {
		t.Fatalf("expected HTTP/2.0, got %v", seenProto.Load())
	}
	if seenAuth.Load() != "Bearer glpat-secret" {
		t.Fatalf("unexpected auth header: %v", seenAuth.Load())
	}
	if snap.Forge != domain.ForgeGitLab || snap.State != domain.StateOpen || snap.Username != "alice" || !snap.Draft || snap.DetailedMergeStatus != "not_approved" {
		t.Fatalf("unexpected snap basics: %+v", snap)
	}
	if !slices.Equal(snap.Reviews.ChangesRequestedBy, []string{"carol"}) {
		t.Fatalf("unexpected changes_requested_by: %+v", snap.Reviews.ChangesRequestedBy)
	}
	if snap.CI == nil || snap.CI.Pipeline == nil || snap.CI.Pipeline.ID != 100 || snap.CI.Status != "failed" || snap.CI.Checks != nil {
		t.Fatalf("unexpected CI: %+v", snap.CI)
	}
	if len(snap.CI.Failed) != 2 || snap.CI.Failed[0].Name != "unit" ||
		snap.CI.Failed[1].Name != "e2e" || snap.CI.Failed[1].URL != testWeb+"/-/pipelines/100" {
		t.Fatalf("unexpected failed jobs: %+v", snap.CI.Failed)
	}
	if len(snap.CI.Pipeline.Downstream) != 2 || snap.CI.Pipeline.Downstream[0].Status != "manual" || snap.CI.Pipeline.Downstream[1].Status != "failed" {
		t.Fatalf("unexpected downstream: %+v", snap.CI.Pipeline.Downstream)
	}
	if len(snap.UnresolvedThreads) != 1 || snap.UnresolvedThreads[0].Body != "please fix" ||
		*snap.UnresolvedThreads[0].Path != "src/b.ts" || snap.UnresolvedThreads[0].Line == nil || *snap.UnresolvedThreads[0].Line != 42 ||
		snap.UnresolvedThreads[0].Outdated != nil {
		t.Fatalf("unexpected unresolved threads: %+v", snap.UnresolvedThreads)
	}
	if len(snap.Notes) != 2 || snap.Notes[0].ID != "2" || snap.Notes[1].ID != "3" {
		t.Fatalf("unexpected notes: %+v", snap.Notes)
	}
	if snap.Notes[1].EditedAt != nil {
		t.Fatalf("expected edited_at=nil when lastEditedAt==createdAt, got %v", *snap.Notes[1].EditedAt)
	}
}

func TestForgeErrorMappingParity(t *testing.T) {
	t.Run("empty token fails fast with zero network calls", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
		}))
		defer srv.Close()

		forge := NewForge(NewClient(StaticTokenProvider{}, WithBaseURL(srv.URL)))
		_, err := forge.Read(context.Background(), testRef(t), mr.ReadOptions{})
		var mrErr *domain.MrError
		if !errors.As(err, &mrErr) || mrErr.Code != domain.ErrForgeUnavailable {
			t.Fatalf("got %v, want FORGE_UNAVAILABLE", err)
		}
		if calls.Load() != 0 {
			t.Fatalf("expected 0 HTTP calls when unauthenticated, got %d", calls.Load())
		}
	})

	cases := []struct {
		name          string
		status        int
		headers       map[string]string
		body          any
		wantCode      domain.ErrorCode
		wantSubstring string
	}{
		{
			name:          "HTTP 401 is FORGE_UNAVAILABLE with login hint",
			status:        http.StatusUnauthorized,
			body:          map[string]any{"errors": []any{map[string]any{"message": "Invalid token"}}},
			wantCode:      domain.ErrForgeUnavailable,
			wantSubstring: "glab auth login --hostname gitlab.com",
		},
		{
			name:          "HTTP 429 unauthenticated_traffic_per_ip is FORGE_UNAVAILABLE",
			status:        http.StatusTooManyRequests,
			headers:       map[string]string{"Ratelimit-Name": "unauthenticated_traffic_per_ip"},
			body:          map[string]any{"message": "Retry later"},
			wantCode:      domain.ErrForgeUnavailable,
			wantSubstring: "GITLAB_ACCESS_TOKEN",
		},
		{
			name:     "HTTP 429 authenticated throttle is FORGE_ERROR",
			status:   http.StatusTooManyRequests,
			headers:  map[string]string{"Ratelimit-Name": "throttle_authenticated_api"},
			body:     map[string]any{"message": "Retry later"},
			wantCode: domain.ErrForgeError,
		},
		{
			name:   "currentUser null is FORGE_UNAVAILABLE",
			status: http.StatusOK,
			body: map[string]any{
				"data": map[string]any{"currentUser": nil, "project": nil},
			},
			wantCode:      domain.ErrForgeUnavailable,
			wantSubstring: "OAUTH_TOKEN",
		},
		{
			name:   "GraphQL errors pinned verbatim even when field nulled",
			status: http.StatusOK,
			body: map[string]any{
				"data":   makeMRPayload(map[string]any{"detailedMergeStatus": nil})["data"],
				"errors": []any{map[string]any{"message": "Merge status is unavailable"}},
			},
			wantCode:      domain.ErrForgeError,
			wantSubstring: "Merge status is unavailable",
		},
		{
			name:     "HTTP 404 is NOT_FOUND",
			status:   http.StatusNotFound,
			body:     map[string]any{"message": "404 Project Not Found"},
			wantCode: domain.ErrNotFound,
		},
		{
			name:     "HTTP 502 is FORGE_ERROR",
			status:   http.StatusBadGateway,
			body:     map[string]any{"message": "bad gateway"},
			wantCode: domain.ErrForgeError,
		},
		{
			name:          "diffHeadSha null fails fast before pagination",
			status:        http.StatusOK,
			body:          makeMRPayload(map[string]any{"diffHeadSha": nil, "discussions": map[string]any{"pageInfo": map[string]any{"hasNextPage": true, "endCursor": "c1"}, "nodes": []any{}}}),
			wantCode:      domain.ErrForgeError,
			wantSubstring: "no head commit for group/sub/project!7",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				for k, v := range tc.headers {
					w.Header().Set(k, v)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_ = json.NewEncoder(w).Encode(tc.body)
			}))
			defer srv.Close()

			forge := NewForge(NewClient(StaticTokenProvider{Token: Token{Value: "tok"}}, WithBaseURL(srv.URL)))
			_, err := forge.Read(context.Background(), testRef(t), mr.ReadOptions{})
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

func TestParallelNotesAndDiscussionsPagination(t *testing.T) {
	// Barrier proves notes pagination and discussions pagination run concurrently in 2 goroutines.
	var (
		mu               sync.Mutex
		notesArrived     = make(chan struct{})
		discArrived      = make(chan struct{})
		bothConcurrently atomic.Bool
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlReqPayload
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")

		switch {
		case strings.Contains(req.Query, "before: $before"):
			mu.Lock()
			select {
			case <-notesArrived:
			default:
				close(notesArrived)
			}
			mu.Unlock()
			select {
			case <-discArrived:
				bothConcurrently.Store(true)
			case <-time.After(2 * time.Second):
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"project": map[string]any{
						"mergeRequest": map[string]any{
							"notes": map[string]any{
								"pageInfo": map[string]any{"hasPreviousPage": false, "startCursor": nil},
								"nodes": []any{
									map[string]any{
										"id": "gid://gitlab/Note/3", "system": false, "body": "old",
										"createdAt": "2026-11-01T00:00:00Z", "lastEditedAt": "2026-11-01T00:00:00Z",
										"resolvedAt": nil, "url": testWeb + "#3", "author": map[string]any{"username": "alice"},
										"position": nil, "discussion": nil,
									},
								},
							},
						},
					},
				},
			})

		case strings.Contains(req.Query, "after: $after"):
			mu.Lock()
			select {
			case <-discArrived:
			default:
				close(discArrived)
			}
			mu.Unlock()
			select {
			case <-notesArrived:
				bothConcurrently.Store(true)
			case <-time.After(2 * time.Second):
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"project": map[string]any{
						"mergeRequest": map[string]any{
							"discussions": map[string]any{
								"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
								"nodes": []any{
									map[string]any{
										"resolvable": true, "resolved": false,
										"notes": map[string]any{"nodes": []any{map[string]any{
											"body": "second page thread", "url": testWeb + "#d2",
											"author": map[string]any{"username": "bob"}, "position": nil,
										}}},
									},
								},
							},
						},
					},
				},
			})

		default:
			_ = json.NewEncoder(w).Encode(makeMRPayload(map[string]any{
				"notes": map[string]any{
					"pageInfo": map[string]any{"hasPreviousPage": true, "startCursor": "note-cur-1"},
					"nodes": []any{
						map[string]any{
							"id": "gid://gitlab/Note/5", "system": false, "body": "new",
							"createdAt": "2026-11-03T00:00:00Z", "lastEditedAt": "2026-11-03T00:00:00Z",
							"resolvedAt": nil, "url": testWeb + "#5", "author": map[string]any{"username": "alice"},
							"position": nil, "discussion": nil,
						},
					},
				},
				"discussions": map[string]any{
					"pageInfo": map[string]any{"hasNextPage": true, "endCursor": "disc-cur-1"},
					"nodes": []any{
						map[string]any{
							"resolvable": true, "resolved": true,
							"notes": map[string]any{"nodes": []any{map[string]any{
								"body": "first page thread", "url": testWeb + "#d1",
								"author": map[string]any{"username": "bob"}, "position": nil,
							}}},
						},
					},
				},
			}))
		}
	}))
	defer srv.Close()

	forge := NewForge(NewClient(StaticTokenProvider{Token: Token{Value: "tok"}}, WithBaseURL(srv.URL)))
	snap, err := forge.Read(context.Background(), testRef(t), mr.ReadOptions{NotesAfter: "2026-11-02T00:00:00Z"})
	if err != nil {
		t.Fatalf("Read error: %v", err)
	}
	if !bothConcurrently.Load() {
		t.Fatal("expected notes and discussions pagination to run concurrently")
	}
	if len(snap.Notes) != 2 || snap.Notes[0].ID != "3" || snap.Notes[1].ID != "5" {
		t.Fatalf("expected oldest-first notes [3, 5], got %+v", snap.Notes)
	}
	if len(snap.UnresolvedThreads) != 1 || snap.UnresolvedThreads[0].Body != "second page thread" {
		t.Fatalf("unexpected discussions: %+v", snap.UnresolvedThreads)
	}
}

func TestBatchedAndLRUCachedCommitParents(t *testing.T) {
	mergeRef := "refs/merge-requests/7/merge"
	shaPruned := strings.Repeat("1", 40)
	shaMatch := strings.Repeat("2", 40)
	shaErrLater := strings.Repeat("3", 40)

	var (
		restCalls     atomic.Int32
		inFlight      atomic.Int32
		maxInFlight   atomic.Int32
		sawEscapedURI atomic.Bool
		sawBearerTok  atomic.Bool
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v4/projects/") {
			restCalls.Add(1)
			if strings.Contains(r.RequestURI, "/api/v4/projects/group%2Fsub%2Fproject/repository/commits/") {
				sawEscapedURI.Store(true)
			}
			if r.Header.Get("Authorization") == "Bearer glpat-pat" && r.Header.Get("PRIVATE-TOKEN") == "" {
				sawBearerTok.Store(true)
			}

			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(40 * time.Millisecond)
			inFlight.Add(-1)

			switch {
			case strings.HasSuffix(r.RequestURI, shaPruned):
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": "404 Commit Not Found"})
			case strings.HasSuffix(r.RequestURI, shaMatch):
				_ = json.NewEncoder(w).Encode(map[string]any{"parent_ids": []string{"other", testHead}})
			case strings.HasSuffix(r.RequestURI, shaErrLater):
				// Later candidate fails with 403; must be ignored because shaMatch (index 1) wins first!
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": "403 Forbidden"})
			}
			return
		}

		var req gqlReqPayload
		_ = json.NewDecoder(r.Body).Decode(&req)
		if strings.Contains(req.Query, "pipelines(ids: [$id]") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"project": map[string]any{
						"mergeRequest": map[string]any{
							"pipelines": map[string]any{
								"nodes": []any{
									map[string]any{
										"id": "gid://gitlab/Ci::Pipeline/202", "status": "RUNNING",
										"sha": shaMatch, "ref": mergeRef,
										"path": "/group/sub/project/-/pipelines/202", "finishedAt": nil,
										"jobs": map[string]any{"nodes": []any{}},
									},
								},
							},
						},
					},
				},
			})
			return
		}

		_ = json.NewEncoder(w).Encode(makeMRPayload(map[string]any{
			"headPipeline": nil,
			"pipelines": map[string]any{
				"nodes": []any{
					map[string]any{"id": "gid://gitlab/Ci::Pipeline/203", "sha": shaPruned, "ref": mergeRef},
					map[string]any{"id": "gid://gitlab/Ci::Pipeline/202", "sha": shaMatch, "ref": mergeRef},
					map[string]any{"id": "gid://gitlab/Ci::Pipeline/201", "sha": shaErrLater, "ref": mergeRef},
				},
			},
		}))
	}))
	defer srv.Close()

	forge := NewForge(NewClient(StaticTokenProvider{Token: Token{Value: "glpat-pat"}}, WithBaseURL(srv.URL)))

	// First read: fetches batch concurrently, ignores 404 pruned commit, picks index 1 (ignoring 403 at index 2).
	snap, err := forge.Read(context.Background(), testRef(t), mr.ReadOptions{})
	if err != nil {
		t.Fatalf("first Read error: %v", err)
	}
	if snap.CI == nil || snap.CI.Pipeline == nil || snap.CI.Pipeline.ID != 202 || snap.CI.Status != "running" {
		t.Fatalf("unexpected selected CI: %+v", snap.CI)
	}
	if !sawEscapedURI.Load() {
		t.Fatal("expected %2F preserved in REST commit URL")
	}
	if !sawBearerTok.Load() {
		t.Fatal("expected Authorization: Bearer header (not PRIVATE-TOKEN) on REST commitParents call")
	}
	if maxInFlight.Load() < 2 {
		t.Fatalf("expected concurrent commitParents batching, maxInFlight=%d", maxInFlight.Load())
	}
	callsAfterFirst := restCalls.Load()
	if callsAfterFirst != 3 {
		t.Fatalf("expected 3 REST calls in first batch, got %d", callsAfterFirst)
	}

	// Second read: shaPruned (404) and shaMatch (hit) are BOTH LRU-cached; only non-cached 403 may re-run
	// (or 0 calls for shaPruned & shaMatch). Let's verify shaPruned + shaMatch hit cache!
	snap2, err := forge.Read(context.Background(), testRef(t), mr.ReadOptions{})
	if err != nil {
		t.Fatalf("second Read error: %v", err)
	}
	if snap2.CI == nil || snap2.CI.Pipeline == nil || snap2.CI.Pipeline.ID != 202 {
		t.Fatalf("unexpected second CI: %+v", snap2.CI)
	}
	// Only shaErrLater (403, not cached) is called again -> total 4 (not 6!)
	if restCalls.Load() != 4 {
		t.Fatalf("expected LRU cache hit for pruned 404 + matched commit (total 4 REST calls), got %d", restCalls.Load())
	}
}

func TestWatchWakesImmediatelyOnEditedNoteDraftThreadResolveAndFallbackPipeline(t *testing.T) {
	ref := testRef(t)
	mergeRef := "refs/merge-requests/7/merge"
	staleHeadPipelineSHA := strings.Repeat("9", 40)
	fallbackMergeSHA := strings.Repeat("2", 40)

	t.Run("wakes immediately on edited older comment when newer note exists", func(t *testing.T) {
		var tick atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := tick.Add(1)
			w.Header().Set("Content-Type", "application/json")
			note10Edited := "2026-11-01T10:00:00Z"
			note10Body := "original"
			if n >= 2 {
				note10Edited = "2026-11-01T12:00:00Z"
				note10Body = "edited older note"
			}
			_ = json.NewEncoder(w).Encode(makeMRPayload(map[string]any{
				"notes": map[string]any{
					"pageInfo": map[string]any{"hasPreviousPage": false, "startCursor": nil},
					"nodes": []any{
						map[string]any{"id": "gid://gitlab/Note/10", "system": false, "body": note10Body, "createdAt": "2026-11-01T10:00:00Z", "lastEditedAt": note10Edited, "resolvedAt": nil, "url": testWeb + "#10", "author": map[string]any{"username": "bob"}, "position": nil, "discussion": nil},
						map[string]any{"id": "gid://gitlab/Note/11", "system": false, "body": "newer note", "createdAt": "2026-11-01T11:00:00Z", "lastEditedAt": "2026-11-01T11:00:00Z", "resolvedAt": nil, "url": testWeb + "#11", "author": map[string]any{"username": "alice"}, "position": nil, "discussion": nil},
					},
				},
			}))
		}))
		defer srv.Close()

		clk := shared.NewFakeClock(time.Unix(1000, 0))
		svc := mr.NewService(NewForge(NewClient(StaticTokenProvider{Token: Token{Value: "tok"}}, WithBaseURL(srv.URL))), clk)

		type res struct {
			out domain.WatchOutput
			err error
		}
		done := make(chan res, 1)
		go func() {
			out, err := svc.Watch(context.Background(), mr.WatchInput{Ref: ref, Timeout: time.Minute, Interval: 10 * time.Second})
			done <- res{out, err}
		}()

		if !clk.WaitForWaiters(2, time.Second) {
			t.Fatal("waiting for poll sleep")
		}
		clk.Advance(10 * time.Second)
		r := <-done
		if r.err != nil || r.out.Status != domain.WatchWoke {
			t.Fatalf("got out=%+v err=%v", r.out, r.err)
		}
		if len(r.out.Changes) != 1 || r.out.Changes[0].ChangeKind() != "comments" {
			t.Fatalf("expected comments change, got %+v", r.out.Changes)
		}
		if tick.Load() != 2 {
			t.Fatalf("expected wake on tick 2, took %d ticks", tick.Load())
		}
	})

	t.Run("wakes immediately when thread resolved on draft MR with unchanged detailedMergeStatus", func(t *testing.T) {
		var tick atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := tick.Add(1)
			w.Header().Set("Content-Type", "application/json")
			resolved := n >= 2
			_ = json.NewEncoder(w).Encode(makeMRPayload(map[string]any{
				"draft":               true,
				"detailedMergeStatus": "DRAFT_STATUS",
				"discussions": map[string]any{
					"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil},
					"nodes": []any{
						map[string]any{
							"resolvable": true,
							"resolved":   resolved,
							"notes": map[string]any{"nodes": []any{map[string]any{
								"body": "nit", "url": testWeb + "#d1",
								"author": map[string]any{"username": "bob"}, "position": nil,
							}}},
						},
					},
				},
			}))
		}))
		defer srv.Close()

		clk := shared.NewFakeClock(time.Unix(1000, 0))
		svc := mr.NewService(NewForge(NewClient(StaticTokenProvider{Token: Token{Value: "tok"}}, WithBaseURL(srv.URL))), clk)

		type res struct {
			out domain.WatchOutput
			err error
		}
		done := make(chan res, 1)
		go func() {
			out, err := svc.Watch(context.Background(), mr.WatchInput{Ref: ref, Timeout: time.Minute, Interval: 10 * time.Second})
			done <- res{out, err}
		}()

		if !clk.WaitForWaiters(2, time.Second) {
			t.Fatal("waiting for poll sleep")
		}
		clk.Advance(10 * time.Second)
		r := <-done
		if r.err != nil || r.out.Status != domain.WatchWoke {
			t.Fatalf("got out=%+v err=%v", r.out, r.err)
		}
		if len(r.out.Changes) != 1 || r.out.Changes[0].ChangeKind() != "verdict" {
			t.Fatalf("expected verdict change, got %+v", r.out.Changes)
		}
		if tick.Load() != 2 {
			t.Fatalf("expected wake on tick 2, took %d ticks", tick.Load())
		}
	})

	t.Run("wakes immediately when fallback merge-ref pipeline finishes while headPipeline is stale", func(t *testing.T) {
		var mrReads atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v4/projects/") {
				_ = json.NewEncoder(w).Encode(map[string]any{"parent_ids": []string{"base", testHead}})
				return
			}
			var req gqlReqPayload
			_ = json.NewDecoder(r.Body).Decode(&req)
			if strings.Contains(req.Query, "pipelines(ids: [$id]") {
				status := "RUNNING"
				var finishedAt any
				if mrReads.Load() >= 2 {
					status = "SUCCESS"
					finishedAt = "2026-11-01T12:00:00Z"
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": map[string]any{
						"project": map[string]any{
							"mergeRequest": map[string]any{
								"pipelines": map[string]any{
									"nodes": []any{
										map[string]any{
											"id": "gid://gitlab/Ci::Pipeline/300", "status": status,
											"sha": fallbackMergeSHA, "ref": mergeRef,
											"path": "/group/sub/project/-/pipelines/300", "finishedAt": finishedAt,
											"jobs": map[string]any{"nodes": []any{}},
										},
									},
								},
							},
						},
					},
				})
				return
			}

			mrReads.Add(1)
			_ = json.NewEncoder(w).Encode(makeMRPayload(map[string]any{
				"headPipeline": map[string]any{
					"id": "gid://gitlab/Ci::Pipeline/99", "status": "SUCCESS",
					"sha": staleHeadPipelineSHA, "ref": "feature",
					"path": "/group/sub/project/-/pipelines/99", "finishedAt": "2026-11-01T08:00:00Z",
					"jobs": map[string]any{"nodes": []any{}},
				},
				"pipelines": map[string]any{
					"nodes": []any{
						map[string]any{"id": "gid://gitlab/Ci::Pipeline/300", "sha": fallbackMergeSHA, "ref": mergeRef},
					},
				},
			}))
		}))
		defer srv.Close()

		clk := shared.NewFakeClock(time.Unix(1000, 0))
		svc := mr.NewService(NewForge(NewClient(StaticTokenProvider{Token: Token{Value: "tok"}}, WithBaseURL(srv.URL))), clk)

		type res struct {
			out domain.WatchOutput
			err error
		}
		done := make(chan res, 1)
		go func() {
			out, err := svc.Watch(context.Background(), mr.WatchInput{Ref: ref, Timeout: time.Minute, Interval: 10 * time.Second})
			done <- res{out, err}
		}()

		if !clk.WaitForWaiters(2, time.Second) {
			t.Fatal("waiting for poll sleep")
		}
		clk.Advance(10 * time.Second)
		r := <-done
		if r.err != nil || r.out.Status != domain.WatchWoke {
			t.Fatalf("got out=%+v err=%v", r.out, r.err)
		}
		if len(r.out.Changes) < 1 || r.out.Changes[0].ChangeKind() != "ci_finished" {
			t.Fatalf("expected ci_finished change, got %+v", r.out.Changes)
		}
		if mrReads.Load() != 2 {
			t.Fatalf("expected wake on tick 2, took %d reads", mrReads.Load())
		}
	})
}

func TestPaginationCapsAndNullCursorErrors(t *testing.T) {
	noteNode := map[string]any{
		"id": "gid://gitlab/Note/9", "system": false, "body": "note 9",
		"createdAt": "2026-11-05T00:00:00Z", "lastEditedAt": "2026-11-05T00:00:00Z",
		"resolvedAt": nil, "url": testWeb + "#9", "author": map[string]any{"username": "alice"},
		"position": nil, "discussion": nil,
	}

	t.Run("notes page cap hit after 10 pages", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if n == 1 {
				_ = json.NewEncoder(w).Encode(makeMRPayload(map[string]any{
					"notes": map[string]any{
						"pageInfo": map[string]any{"hasPreviousPage": true, "startCursor": "cur"},
						"nodes":    []any{noteNode},
					},
				}))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"project": map[string]any{
						"mergeRequest": map[string]any{
							"notes": map[string]any{
								"pageInfo": map[string]any{"hasPreviousPage": true, "startCursor": fmt.Sprintf("cur-%d", n)},
								"nodes":    []any{noteNode},
							},
						},
					},
				},
			})
		}))
		defer srv.Close()

		forge := NewForge(NewClient(StaticTokenProvider{Token: Token{Value: "tok"}}, WithBaseURL(srv.URL)))
		_, err := forge.Read(context.Background(), testRef(t), mr.ReadOptions{NotesAfter: "2026-11-01T00:00:00Z"})
		var mrErr *domain.MrError
		if !errors.As(err, &mrErr) || mrErr.Code != domain.ErrForgeError || !strings.Contains(mrErr.Message, "More than 1000 notes") {
			t.Fatalf("got %v, want FORGE_ERROR notes cap", err)
		}
		if calls.Load() != 10 {
			t.Fatalf("expected 10 calls, got %d", calls.Load())
		}
	})

	t.Run("discussions null cursor fails immediately", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(makeMRPayload(map[string]any{
				"discussions": map[string]any{
					"pageInfo": map[string]any{"hasNextPage": true, "endCursor": nil},
					"nodes":    []any{},
				},
			}))
		}))
		defer srv.Close()

		forge := NewForge(NewClient(StaticTokenProvider{Token: Token{Value: "tok"}}, WithBaseURL(srv.URL)))
		_, err := forge.Read(context.Background(), testRef(t), mr.ReadOptions{})
		var mrErr *domain.MrError
		if !errors.As(err, &mrErr) || mrErr.Code != domain.ErrForgeError || !strings.Contains(mrErr.Message, "no cursor") {
			t.Fatalf("got %v, want FORGE_ERROR null cursor", err)
		}
	})
}

func TestTokenRefreshAndRetryOn401(t *testing.T) {
	t.Run("graphql 401 refreshes once and retries once with fresh token", func(t *testing.T) {
		var tokenValue atomic.Value
		tokenValue.Store("oauth-stale")
		var refreshCalls, httpCalls atomic.Int32

		p := NewDefaultTokenProvider(func(string) string { return "" })
		p.readFile = func(string) ([]byte, error) { return nil, errors.New("no file") }
		p.runGlabStatus = func(context.Context) (string, error) {
			return "gitlab.com\n  ✓ Token: " + tokenValue.Load().(string) + "\n", nil
		}
		p.runGlabRefresh = func(context.Context) error {
			refreshCalls.Add(1)
			tokenValue.Store("oauth-fresh")
			return nil
		}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpCalls.Add(1)
			var req gqlReqPayload
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Query == "" {
				t.Errorf("missing or invalid GraphQL body on attempt %d: err=%v", httpCalls.Load(), err)
			}
			w.Header().Set("Content-Type", "application/json")
			if r.Header.Get("Authorization") != "Bearer oauth-fresh" {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": "401 Unauthorized"})
				return
			}
			_ = json.NewEncoder(w).Encode(makeMRPayload(nil))
		}))
		defer srv.Close()

		forge := NewForge(NewClient(p, WithBaseURL(srv.URL)))
		snap, err := forge.Read(context.Background(), testRef(t), mr.ReadOptions{})
		if err != nil || snap == nil || snap.Head != testHead {
			t.Fatalf("expected success after refresh, got snap=%+v err=%v", snap, err)
		}
		if refreshCalls.Load() != 1 {
			t.Fatalf("refreshCalls = %d, want 1", refreshCalls.Load())
		}
		if httpCalls.Load() != 2 {
			t.Fatalf("httpCalls = %d, want 2 (initial 401 + single retry)", httpCalls.Load())
		}
	})

	t.Run("CommitParents 401 refreshes once and retries once with fresh token", func(t *testing.T) {
		var tokenValue atomic.Value
		tokenValue.Store("oauth-stale")
		var refreshCalls, httpCalls atomic.Int32

		p := NewDefaultTokenProvider(func(string) string { return "" })
		p.readFile = func(string) ([]byte, error) { return nil, errors.New("no file") }
		p.runGlabStatus = func(context.Context) (string, error) {
			return "gitlab.com\n  ✓ Token: " + tokenValue.Load().(string) + "\n", nil
		}
		p.runGlabRefresh = func(context.Context) error {
			refreshCalls.Add(1)
			tokenValue.Store("oauth-fresh")
			return nil
		}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if r.Header.Get("Authorization") != "Bearer oauth-fresh" {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": "401 Unauthorized"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"parent_ids": []string{"parent-1"}})
		}))
		defer srv.Close()

		client := NewClient(p, WithBaseURL(srv.URL))
		parents, err := client.CommitParents(context.Background(), "group/sub/project", "abc123")
		if err != nil || !slices.Equal(parents, []string{"parent-1"}) {
			t.Fatalf("got parents=%v err=%v", parents, err)
		}
		if refreshCalls.Load() != 1 {
			t.Fatalf("refreshCalls = %d, want 1", refreshCalls.Load())
		}
		if httpCalls.Load() != 2 {
			t.Fatalf("httpCalls = %d, want 2", httpCalls.Load())
		}
	})

	t.Run("401 with env var GITLAB_TOKEN does not run glab refresh", func(t *testing.T) {
		var refreshCalls, httpCalls atomic.Int32
		p := NewDefaultTokenProvider(func(k string) string {
			if k == "GITLAB_TOKEN" {
				return "bad-env-token"
			}
			return ""
		})
		p.runGlabRefresh = func(context.Context) error {
			refreshCalls.Add(1)
			return nil
		}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpCalls.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "401 Unauthorized"})
		}))
		defer srv.Close()

		client := NewClient(p, WithBaseURL(srv.URL))
		_, err := client.CommitParents(context.Background(), "group/project", "abc123")
		var ge *GitLabError
		if !errors.As(err, &ge) || ge.Kind != KindUnavailable {
			t.Fatalf("got err=%v, want KindUnavailable", err)
		}
		if refreshCalls.Load() != 0 {
			t.Fatalf("expected 0 glab refresh calls when GITLAB_TOKEN set, got %d", refreshCalls.Load())
		}
		if httpCalls.Load() != 1 {
			t.Fatalf("expected 1 HTTP call (no retry), got %d", httpCalls.Load())
		}
	})

	t.Run("401 stops cleanly after at most 1 refresh and 1 retry", func(t *testing.T) {
		cases := []struct {
			name          string
			refreshErr    error
			postRefresh   string
			wantHTTP      int32
			wantRefreshes int32
		}{
			{
				name:          "retry also returns 401",
				postRefresh:   "oauth-still-bad",
				wantHTTP:      2,
				wantRefreshes: 1,
			},
			{
				name:          "refresh returns same token",
				postRefresh:   "oauth-stale",
				wantHTTP:      1,
				wantRefreshes: 1,
			},
			{
				name:          "refresh fails",
				refreshErr:    errors.New("glab exited 1"),
				postRefresh:   "oauth-fresh",
				wantHTTP:      1,
				wantRefreshes: 1,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var tokenValue atomic.Value
				tokenValue.Store("oauth-stale")
				var refreshCalls, httpCalls atomic.Int32

				p := NewDefaultTokenProvider(func(string) string { return "" })
				p.readFile = func(string) ([]byte, error) { return nil, errors.New("no file") }
				p.runGlabStatus = func(context.Context) (string, error) {
					return "gitlab.com\n  ✓ Token: " + tokenValue.Load().(string) + "\n", nil
				}
				p.runGlabRefresh = func(context.Context) error {
					refreshCalls.Add(1)
					if tc.refreshErr != nil {
						return tc.refreshErr
					}
					tokenValue.Store(tc.postRefresh)
					return nil
				}

				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					httpCalls.Add(1)
					w.WriteHeader(http.StatusUnauthorized)
					_ = json.NewEncoder(w).Encode(map[string]any{"message": "401 Unauthorized"})
				}))
				defer srv.Close()

				client := NewClient(p, WithBaseURL(srv.URL))
				_, err := client.CommitParents(context.Background(), "group/project", "abc123")
				var ge *GitLabError
				if !errors.As(err, &ge) || ge.Kind != KindUnavailable {
					t.Fatalf("got err=%v, want KindUnavailable", err)
				}
				if refreshCalls.Load() != tc.wantRefreshes {
					t.Fatalf("refreshCalls = %d, want %d", refreshCalls.Load(), tc.wantRefreshes)
				}
				if httpCalls.Load() != tc.wantHTTP {
					t.Fatalf("httpCalls = %d, want %d", httpCalls.Load(), tc.wantHTTP)
				}
			})
		}
	})

	t.Run("concurrent 401s coalesce into a single glab refresh", func(t *testing.T) {
		const workers = 6
		var tokenValue atomic.Value
		tokenValue.Store("oauth-stale")
		var refreshCalls atomic.Int32

		// Barrier ensures all workers receive their initial 401 before refresh completes.
		var staleHits atomic.Int32
		allHitStale := make(chan struct{})

		p := NewDefaultTokenProvider(func(string) string { return "" })
		p.readFile = func(string) ([]byte, error) { return nil, errors.New("no file") }
		p.runGlabStatus = func(context.Context) (string, error) {
			return "gitlab.com\n  ✓ Token: " + tokenValue.Load().(string) + "\n", nil
		}
		p.runGlabRefresh = func(context.Context) error {
			refreshCalls.Add(1)
			select {
			case <-allHitStale:
			case <-time.After(2 * time.Second):
			}
			tokenValue.Store("oauth-fresh")
			return nil
		}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Header.Get("Authorization") != "Bearer oauth-fresh" {
				if staleHits.Add(1) == workers {
					close(allHitStale)
				}
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": "401 Unauthorized"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"parent_ids": []string{"p1"}})
		}))
		defer srv.Close()

		client := NewClient(p, WithBaseURL(srv.URL))
		// Prime cache with oauth-stale so all workers start with the same stale token.
		if _, err := p.Resolve(context.Background()); err != nil {
			t.Fatalf("initial Resolve: %v", err)
		}

		var wg sync.WaitGroup
		errs := make(chan error, workers)
		for i := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				parents, err := client.CommitParents(context.Background(), "group/project", fmt.Sprintf("sha-%d", idx))
				if err != nil {
					errs <- err
					return
				}
				if !slices.Equal(parents, []string{"p1"}) {
					errs <- fmt.Errorf("unexpected parents: %v", parents)
				}
			}(i)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("concurrent CommitParents failed: %v", err)
		}
		if refreshCalls.Load() != 1 {
			t.Fatalf("refreshCalls = %d, want 1 (coalesced)", refreshCalls.Load())
		}
	})

	t.Run("concurrent 401s coalesce into a single glab refresh on failure", func(t *testing.T) {
		const workers = 6
		var refreshCalls atomic.Int32

		// Barrier ensures all workers receive their initial 401 before refresh fails.
		var staleHits atomic.Int32
		allHitStale := make(chan struct{})

		p := NewDefaultTokenProvider(func(string) string { return "" })
		p.readFile = func(string) ([]byte, error) { return nil, errors.New("no file") }
		p.runGlabStatus = func(context.Context) (string, error) {
			return "gitlab.com\n  ✓ Token: oauth-stale\n", nil
		}
		p.runGlabRefresh = func(context.Context) error {
			refreshCalls.Add(1)
			select {
			case <-allHitStale:
			case <-time.After(2 * time.Second):
			}
			// Give the final 401 caller time to enter Refresh and attach to the in-flight call.
			time.Sleep(50 * time.Millisecond)
			return errors.New("glab exited 1")
		}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if staleHits.Add(1) == workers {
				close(allHitStale)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "401 Unauthorized"})
		}))
		defer srv.Close()

		client := NewClient(p, WithBaseURL(srv.URL))
		if _, err := p.Resolve(context.Background()); err != nil {
			t.Fatalf("initial Resolve: %v", err)
		}

		var wg sync.WaitGroup
		errs := make(chan error, workers)
		for i := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				_, err := client.CommitParents(context.Background(), "group/project", fmt.Sprintf("sha-%d", idx))
				var ge *GitLabError
				if !errors.As(err, &ge) || ge.Kind != KindUnavailable {
					errs <- fmt.Errorf("worker %d: got err=%v, want KindUnavailable", idx, err)
				}
			}(i)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatal(err)
		}
		if refreshCalls.Load() != 1 {
			t.Fatalf("refreshCalls = %d, want 1 (coalesced on failure)", refreshCalls.Load())
		}
	})
}
