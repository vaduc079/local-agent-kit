package ext

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeScript(t *testing.T, dir, name, body string, mode os.FileMode) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
	return p
}

func TestFindPriorityAndValidation(t *testing.T) {
	root := t.TempDir()
	execDir := filepath.Join(root, "exec")
	homeDir := filepath.Join(root, "home")
	libexecDir := filepath.Join(homeDir, ".local", "libexec", "lak")
	pathDir := filepath.Join(root, "path")

	execFoo := writeScript(t, execDir, "lak-foo", "#!/bin/sh\necho exec\n", 0o755)
	_ = writeScript(t, libexecDir, "lak-foo", "#!/bin/sh\necho libexec\n", 0o755)
	_ = writeScript(t, pathDir, "lak-foo", "#!/bin/sh\necho path\n", 0o755)

	libexecBar := writeScript(t, libexecDir, "lak-bar", "#!/bin/sh\necho libexec\n", 0o755)
	_ = writeScript(t, pathDir, "lak-bar", "#!/bin/sh\necho path\n", 0o755)

	pathBaz := writeScript(t, pathDir, "lak-baz", "#!/bin/sh\necho path\n", 0o755)
	_ = writeScript(t, pathDir, "lak-nonexec", "#!/bin/sh\necho nope\n", 0o644)

	cfg := Config{
		ExecDir: execDir,
		HomeDir: homeDir,
		PathEnv: pathDir,
	}

	got, ok := cfg.Find("foo")
	if !ok || got != execFoo {
		t.Fatalf("Find(foo) = (%q, %v), want (%q, true)", got, ok, execFoo)
	}

	got, ok = cfg.Find("bar")
	if !ok || got != libexecBar {
		t.Fatalf("Find(bar) = (%q, %v), want (%q, true)", got, ok, libexecBar)
	}

	got, ok = cfg.Find("baz")
	if !ok || got != pathBaz {
		t.Fatalf("Find(baz) = (%q, %v), want (%q, true)", got, ok, pathBaz)
	}

	if _, ok := cfg.Find("nonexec"); ok {
		t.Fatal("Find(nonexec) should skip non-executable files")
	}

	for _, invalid := range []string{"", ".", "..", ".hidden", "-flag", "a/b", "a\\b"} {
		if _, ok := cfg.Find(invalid); ok {
			t.Fatalf("Find(%q) = true, want false", invalid)
		}
	}
}

func TestBuiltinShadowingIgnoredAndOversizedManifestRejected(t *testing.T) {
	root := t.TempDir()
	pathDir := filepath.Join(root, "path")
	cacheDir := filepath.Join(root, "cache")

	builtins := []string{"agent", "mr", "merge-request", "pr", "pull-request", "mcp"}
	for _, builtin := range builtins {
		_ = writeScript(t, pathDir, "lak-"+builtin, "#!/bin/sh\necho '{\"name\":\""+builtin+"\",\"description\":\"shadow\"}'\n", 0o755)
	}
	_ = writeScript(t, pathDir, "lak-noisy", "#!/bin/sh\nhead -c 70000 /dev/zero | tr '\\0' 'a'\n", 0o755)
	_ = writeScript(t, pathDir, "lak-valid", "#!/bin/sh\necho '{\"name\":\"valid\",\"description\":\"Valid ext\"}'\n", 0o755)

	cfg := Config{
		PathEnv:  pathDir,
		CacheDir: cacheDir,
	}

	for _, builtin := range builtins {
		if _, ok := cfg.Find(builtin); ok {
			t.Fatalf("Find(%q) should ignore built-in command", builtin)
		}
	}

	exts := cfg.Discover()
	if len(exts) != 2 {
		t.Fatalf("len(exts) = %d, want 2 (noisy + valid, no built-ins): %+v", len(exts), exts)
	}
	if exts[0].Name != "noisy" || exts[0].Description != "" {
		t.Fatalf("oversized manifest should yield empty description, got %+v", exts[0])
	}
	if exts[1].Name != "valid" || exts[1].Description != "Valid ext" {
		t.Fatalf("unexpected valid ext: %+v", exts[1])
	}
}

func TestDiscoverManifestCacheAndInvalidation(t *testing.T) {
	root := t.TempDir()
	execDir := filepath.Join(root, "exec")
	homeDir := filepath.Join(root, "home")
	cacheDir := filepath.Join(root, "cache")
	counterFile := filepath.Join(root, "runs.txt")

	scriptV1 := "#!/bin/sh\n" +
		"echo x >> " + counterFile + "\n" +
		"if [ \"$1\" = \"--lak-manifest\" ]; then\n" +
		"  echo '{\"name\":\"demo\",\"description\":\"Demo extension v1\"}'\n" +
		"fi\n"
	binPath := writeScript(t, execDir, "lak-demo", scriptV1, 0o755)

	cfg := Config{
		ExecDir:  execDir,
		HomeDir:  homeDir,
		CacheDir: cacheDir,
	}

	// First discover: cache miss -> runs script once.
	exts := cfg.Discover()
	if len(exts) != 1 {
		t.Fatalf("len(exts) = %d, want 1", len(exts))
	}
	if exts[0].Name != "demo" || exts[0].Path != binPath || exts[0].Description != "Demo extension v1" {
		t.Fatalf("unexpected ext: %+v", exts[0])
	}
	if runs := countLines(t, counterFile); runs != 1 {
		t.Fatalf("runs after first discover = %d, want 1", runs)
	}

	// Second discover: cache hit -> does NOT spawn script again.
	exts = cfg.Discover()
	if len(exts) != 1 || exts[0].Description != "Demo extension v1" {
		t.Fatalf("unexpected cached ext: %+v", exts)
	}
	if runs := countLines(t, counterFile); runs != 1 {
		t.Fatalf("runs after cached discover = %d, want 1", runs)
	}

	// Update script content + mtime -> cache invalidates and re-probes.
	scriptV2 := "#!/bin/sh\n" +
		"echo x >> " + counterFile + "\n" +
		"if [ \"$1\" = \"--lak-manifest\" ]; then\n" +
		"  echo '{\"name\":\"demo\",\"description\":\"Demo extension v2 updated\"}'\n" +
		"fi\n"
	if err := os.WriteFile(binPath, []byte(scriptV2), 0o755); err != nil {
		t.Fatalf("rewrite script: %v", err)
	}
	future := time.Now().Add(5 * time.Second)
	if err := os.Chtimes(binPath, future, future); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	exts = cfg.Discover()
	if len(exts) != 1 || exts[0].Description != "Demo extension v2 updated" {
		t.Fatalf("unexpected refreshed ext: %+v", exts)
	}
	if runs := countLines(t, counterFile); runs != 2 {
		t.Fatalf("runs after mtime change = %d, want 2", runs)
	}
}

func TestExecReplacesProcess(t *testing.T) {
	if target := os.Getenv("LAK_TEST_EXEC_TARGET"); target != "" {
		err := Exec(target, []string{"hello", "world"}, os.Environ())
		t.Fatalf("Exec returned unexpectedly: %v", err)
	}

	root := t.TempDir()
	script := writeScript(t, root, "lak-echo", "#!/bin/sh\necho \"args:$*\"\n", 0o755)

	cmd := exec.Command(os.Args[0], "-test.run=^TestExecReplacesProcess$")
	cmd.Env = append(os.Environ(), "LAK_TEST_EXEC_TARGET="+script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("subprocess failed: %v\noutput: %s", err, out)
	}
	if strings.TrimSpace(string(out)) != "args:hello world" {
		t.Fatalf("output = %q, want %q", strings.TrimSpace(string(out)), "args:hello world")
	}
}

func countLines(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return 0
	}
	return len(strings.Split(s, "\n"))
}
