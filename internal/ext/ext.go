package ext

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

const (
	prefix           = "lak-"
	manifestTimeout  = 500 * time.Millisecond
	maxManifestBytes = 64 * 1024
)

// Manifest is the JSON object emitted by `lak-<cmd> --lak-manifest`.
type Manifest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// Extension describes an installed Tier 2 `lak-<cmd>` executable.
type Extension struct {
	Name        string
	Path        string
	Description string
}

// Config customizes search paths and cache location for testing.
type Config struct {
	ExecDir  string
	HomeDir  string
	PathEnv  string
	CacheDir string
}

// DefaultConfig resolves search paths from the current executable and process environment.
func DefaultConfig() Config {
	var execDir string
	if exe, err := os.Executable(); err == nil {
		execDir = filepath.Dir(exe)
	}
	home, _ := os.UserHomeDir()
	cacheDir := os.Getenv("XDG_CACHE_HOME")
	if cacheDir == "" && home != "" {
		cacheDir = filepath.Join(home, ".cache")
	}
	return Config{
		ExecDir:  execDir,
		HomeDir:  home,
		PathEnv:  os.Getenv("PATH"),
		CacheDir: cacheDir,
	}
}

// Find locates `lak-<cmd>` in: (1) dir of current executable, (2) ~/.local/libexec/lak, (3) $PATH.
// Rejects names that are empty, start with '.' or '-', or contain path separators.
func Find(cmd string) (string, bool) {
	return DefaultConfig().Find(cmd)
}

// Find locates `lak-<cmd>` using c's search directories.
func (c Config) Find(cmd string) (string, bool) {
	if !isValidName(cmd) || isBuiltin(cmd) {
		return "", false
	}
	binName := prefix + cmd
	for _, dir := range c.searchDirs() {
		candidate := filepath.Join(dir, binName)
		if isExecutableFile(candidate) {
			return candidate, true
		}
	}
	return "", false
}

// Exec replaces the current process with binPath via syscall.Exec (zero wrapper overhead).
func Exec(binPath string, args []string, env []string) error {
	if env == nil {
		env = os.Environ()
	}
	argv := make([]string, 0, len(args)+1)
	argv = append(argv, binPath)
	argv = append(argv, args...)
	return syscall.Exec(binPath, argv, env)
}

// Discover lists installed `lak-<cmd>` binaries using an mtime+size cache at
// $XDG_CACHE_HOME/lak/manifests.json (fallback ~/.cache/lak/manifests.json),
// invoking `lak-<cmd> --lak-manifest` only on cache miss.
func Discover() []Extension {
	return DefaultConfig().Discover()
}

type cacheEntry struct {
	Size        int64  `json:"size"`
	ModTimeUnix int64  `json:"mtime_ns"`
	Description string `json:"description"`
}

// Discover scans search directories and returns sorted extensions using the manifest cache.
func (c Config) Discover() []Extension {
	cachePath := c.manifestCachePath()
	cache := loadCache(cachePath)
	dirty := false

	seenNames := make(map[string]struct{})
	seenPaths := make(map[string]struct{})
	var exts []Extension

	for _, dir := range c.searchDirs() {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			cmd, ok := strings.CutPrefix(name, prefix)
			if !ok || !isValidName(cmd) || isBuiltin(cmd) {
				continue
			}
			if _, dup := seenNames[cmd]; dup {
				continue
			}

			fullPath := filepath.Join(dir, name)
			info, err := os.Stat(fullPath)
			if err != nil || !isExecutableInfo(info) {
				continue
			}

			seenNames[cmd] = struct{}{}
			seenPaths[fullPath] = struct{}{}

			size := info.Size()
			mtime := info.ModTime().UnixNano()

			var desc string
			if cached, hit := cache[fullPath]; hit && cached.Size == size && cached.ModTimeUnix == mtime {
				desc = cached.Description
			} else {
				desc = probeManifest(fullPath)
				cache[fullPath] = cacheEntry{
					Size:        size,
					ModTimeUnix: mtime,
					Description: desc,
				}
				dirty = true
			}

			exts = append(exts, Extension{
				Name:        cmd,
				Path:        fullPath,
				Description: desc,
			})
		}
	}

	// Prune stale cache entries for binaries that no longer exist.
	for path := range cache {
		if _, ok := seenPaths[path]; !ok {
			if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
				delete(cache, path)
				dirty = true
			}
		}
	}

	if dirty && cachePath != "" {
		saveCache(cachePath, cache)
	}

	sort.Slice(exts, func(i, j int) bool {
		return exts[i].Name < exts[j].Name
	})
	return exts
}

func (c Config) searchDirs() []string {
	var dirs []string
	seen := make(map[string]struct{})
	add := func(d string) {
		if d == "" {
			return
		}
		clean := filepath.Clean(d)
		if _, ok := seen[clean]; ok {
			return
		}
		seen[clean] = struct{}{}
		dirs = append(dirs, clean)
	}

	add(c.ExecDir)
	if c.HomeDir != "" {
		add(filepath.Join(c.HomeDir, ".local", "libexec", "lak"))
	}
	for _, d := range filepath.SplitList(c.PathEnv) {
		add(d)
	}
	return dirs
}

func (c Config) manifestCachePath() string {
	if c.CacheDir == "" {
		return ""
	}
	return filepath.Join(c.CacheDir, "lak", "manifests.json")
}

func isValidName(cmd string) bool {
	if cmd == "" || cmd[0] == '.' || cmd[0] == '-' {
		return false
	}
	return !strings.ContainsAny(cmd, "/\\")
}

func isBuiltin(cmd string) bool {
	switch cmd {
	case "agent", "mr", "merge-request", "pr", "pull-request", "mcp":
		return true
	default:
		return false
	}
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	return isExecutableInfo(info)
}

func isExecutableInfo(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

func probeManifest(binPath string) string {
	ctx, cancel := context.WithTimeout(context.Background(), manifestTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, binPath, "--lak-manifest")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return ""
	}
	if err := cmd.Start(); err != nil {
		return ""
	}
	data, readErr := io.ReadAll(io.LimitReader(stdout, maxManifestBytes+1))
	_ = stdout.Close()
	if len(data) > maxManifestBytes {
		cancel()
		_ = cmd.Wait()
		return ""
	}
	if waitErr := cmd.Wait(); readErr != nil || waitErr != nil {
		return ""
	}
	var m Manifest
	if err := json.Unmarshal(bytes.TrimSpace(data), &m); err != nil {
		return ""
	}
	return strings.TrimSpace(m.Description)
}

func loadCache(path string) map[string]cacheEntry {
	cache := make(map[string]cacheEntry)
	if path == "" {
		return cache
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return cache
	}
	_ = json.Unmarshal(data, &cache)
	return cache
}

func saveCache(path string, cache map[string]cacheEntry) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	data, err := json.Marshal(cache)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, "manifests-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
	}
}

// FormatSummary formats an extension line for help output.
func (e Extension) FormatSummary() string {
	if e.Description == "" {
		return fmt.Sprintf("  %s", e.Name)
	}
	return fmt.Sprintf("  %-14s %s", e.Name, e.Description)
}
