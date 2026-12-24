package app

import (
	"bytes"
	"context"
	"encoding/json"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vaduc079/local-agent-kit/internal/agent"
	agentdomain "github.com/vaduc079/local-agent-kit/internal/agent/domain"
	"github.com/vaduc079/local-agent-kit/internal/mr"
	mrdomain "github.com/vaduc079/local-agent-kit/internal/mr/domain"
	"github.com/vaduc079/local-agent-kit/internal/shared"
)

const modulePath = "github.com/vaduc079/local-agent-kit"

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("could not locate go.mod from test working directory")
		}
		dir = parent
	}
}

func TestZeroThirdPartyDependenciesInGoMod(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot(t), "go.mod"))
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "require") {
			t.Fatalf("go.mod must have zero third-party dependencies, found: %q", trimmed)
		}
	}
}

func TestPackageLayerBoundaries(t *testing.T) {
	root := repoRoot(t)
	fset := token.NewFileSet()

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "dist" || name == "bin" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}

		relDir, err := filepath.Rel(root, filepath.Dir(path))
		if err != nil {
			return err
		}
		pkgPath := filepath.ToSlash(relDir)

		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}

		for _, spec := range file.Imports {
			imp, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("unquote import in %s: %v", path, err)
			}

			// Enforce 100% stdlib + own module only (zero third-party imports).
			if isThirdParty(imp) {
				t.Errorf("%s imports third-party package %q", path, imp)
				continue
			}

			internalImp, isInternal := strings.CutPrefix(imp, modulePath+"/")
			if !isInternal {
				continue // stdlib import
			}

			checkBoundary(t, path, pkgPath, internalImp)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk repo: %v", err)
	}
}

func isThirdParty(imp string) bool {
	if imp == modulePath || strings.HasPrefix(imp, modulePath+"/") {
		return false
	}
	// Go stdlib packages never contain a dot in their first path element.
	first, _, _ := strings.Cut(imp, "/")
	return strings.Contains(first, ".")
}

func checkBoundary(t *testing.T, file, pkg, imp string) {
	t.Helper()
	switch {
	case pkg == "internal/shared" || pkg == "internal/ext":
		t.Errorf("%s (%s) must import stdlib only, found %q", file, pkg, imp)

	case pkg == "internal/agent/domain" || pkg == "internal/mr/domain":
		if imp != "internal/shared" && imp != pkg {
			t.Errorf("%s (%s) may import ONLY stdlib + internal/shared, found %q", file, pkg, imp)
		}

	case pkg == "internal/agent":
		if strings.HasPrefix(imp, "internal/integrations/") ||
			imp == "internal/app" || imp == "internal/cli" || imp == "internal/mcp" ||
			strings.HasPrefix(imp, "internal/mr") {
			t.Errorf("%s (%s) violates layer boundary importing %q", file, pkg, imp)
		}

	case pkg == "internal/mr":
		if strings.HasPrefix(imp, "internal/integrations/") ||
			imp == "internal/app" || imp == "internal/cli" || imp == "internal/mcp" ||
			strings.HasPrefix(imp, "internal/agent") {
			t.Errorf("%s (%s) violates layer boundary importing %q", file, pkg, imp)
		}

	case strings.HasPrefix(pkg, "internal/integrations/"):
		tool := strings.TrimPrefix(pkg, "internal/integrations/")
		tool, _, _ = strings.Cut(tool, "/")
		if other, ok := strings.CutPrefix(imp, "internal/integrations/"); ok {
			otherTool, _, _ := strings.Cut(other, "/")
			if otherTool != tool {
				t.Errorf("%s (%s) must not import sibling integration %q", file, pkg, imp)
			}
		}
		if imp == "internal/app" || imp == "internal/cli" || imp == "internal/mcp" {
			t.Errorf("%s (%s) violates layer boundary importing %q", file, pkg, imp)
		}

	case pkg == "internal/cli" || pkg == "internal/mcp":
		if strings.HasPrefix(imp, "internal/integrations/") || imp == "internal/app" {
			t.Errorf("%s (%s) violates layer boundary importing %q", file, pkg, imp)
		}
	}
}

type stubRuntime struct {
	launchInfo agentdomain.RuntimeInfo
}

func (r *stubRuntime) Launch(_ context.Context, _ agent.LaunchSpec) (agentdomain.RuntimeInfo, error) {
	return r.launchInfo, nil
}
func (r *stubRuntime) Read(_ context.Context, _ string) (agent.ReadResult, error) {
	return agent.ReadResult{Gone: true}, nil
}
func (r *stubRuntime) TypeText(_ context.Context, _, _ string) error   { return nil }
func (r *stubRuntime) SubmitText(_ context.Context, _, _ string) error { return nil }
func (r *stubRuntime) Close(_ context.Context, _ string) (bool, error) { return false, nil }
func (r *stubRuntime) Watch(_ context.Context, _ string) (agent.WatchStream, error) {
	return nil, agentdomain.NewError(agentdomain.ErrRuntimeError, "unused")
}

type stubForge struct {
	snap *mrdomain.MrSnapshot
}

func (f *stubForge) Read(_ context.Context, _ mrdomain.MrRef, _ mr.ReadOptions) (*mrdomain.MrSnapshot, error) {
	return f.snap, nil
}

func TestAppWiringEndToEnd(t *testing.T) {
	clk := shared.NewFakeClock(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	rt := &stubRuntime{
		launchInfo: agentdomain.RuntimeInfo{Name: "rex", Session: "s1", Window: "w1", Block: "b1"},
	}
	fg := &stubForge{
		snap: &mrdomain.MrSnapshot{
			Username:            "alice",
			State:               mrdomain.StateOpen,
			Head:                "deadbeef",
			DetailedMergeStatus: "mergeable",
			Reviews:             mrdomain.Reviews{Approved: true, ApprovedBy: []string{"bob"}, ChangesRequestedBy: []string{}},
		},
	}

	t.Run("CLI agent new through app.Run", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run(context.Background(), []string{
			"agent", "new", "--harness", "claude", "--model", "sonnet", "--", "hello",
		}, Dependencies{
			Clock: clk,
			Env: func(k string) string {
				if k == "REX_BLOCK" {
					return "caller"
				}
				return ""
			},
			Getwd:   func() (string, error) { return "/repo", nil },
			Stdin:   strings.NewReader(""),
			Stdout:  &stdout,
			Stderr:  &stderr,
			Runtime: rt,
			Forge:   fg,
		})
		if code != 0 || stderr.Len() != 0 {
			t.Fatalf("code=%d stderr=%q", code, stderr.String())
		}
		var out map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if out["id"] != "b1" {
			t.Fatalf("out = %v", out)
		}
	})

	t.Run("MCP merge_request_inspect through app.Run for GitLab and GitHub", func(t *testing.T) {
		for _, url := range []string{
			"https://gitlab.com/g/p/-/merge_requests/1",
			"https://github.com/o/r/pull/1",
		} {
			var stdout, stderr bytes.Buffer
			req := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"merge_request_inspect","arguments":{"url":"` + url + `"}}}` + "\n"
			code := Run(context.Background(), []string{"mcp"}, Dependencies{
				Clock:   clk,
				Env:     func(string) string { return "" },
				Stdin:   strings.NewReader(req),
				Stdout:  &stdout,
				Stderr:  &stderr,
				Runtime: rt,
				Forge:   fg,
			})
			if code != 0 || stderr.Len() != 0 {
				t.Fatalf("url=%s code=%d stderr=%q", url, code, stderr.String())
			}
			if !strings.Contains(stdout.String(), `"deadbeef"`) {
				t.Fatalf("url=%s unexpected MCP output: %s", url, stdout.String())
			}
		}
	})
}
