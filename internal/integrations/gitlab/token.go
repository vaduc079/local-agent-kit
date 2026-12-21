package gitlab

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
)

const glabStatusTimeout = 5 * time.Second

type Token struct {
	Value string
}

type TokenProvider interface {
	Resolve(ctx context.Context) (Token, error)
}

// StaticTokenProvider always returns a fixed token (useful in tests).
type StaticTokenProvider struct {
	Token Token
}

func (p StaticTokenProvider) Resolve(context.Context) (Token, error) {
	return p.Token, nil
}

type refreshCall struct {
	failedToken string
	done        chan struct{}
	tok         Token
	ok          bool
}

// DefaultTokenProvider resolves a gitlab.com token without spawning glab when possible,
// following glab's precedence:
//  1. GITLAB_TOKEN
//  2. GITLAB_ACCESS_TOKEN
//  3. OAUTH_TOKEN
//  4. glab-cli/config.yml ($GLAB_CONFIG_DIR, $XDG_CONFIG_HOME, os.UserConfigDir, or $HOME/.config)
//  5. Cached one-time fallback: `glab auth status -t --hostname gitlab.com`
type DefaultTokenProvider struct {
	getenv         func(string) string
	userConfigDir  func() (string, error)
	readFile       func(string) ([]byte, error)
	runGlabStatus  func(ctx context.Context) (string, error)
	runGlabRefresh func(ctx context.Context) error

	mu         sync.Mutex
	resolved   bool
	cached     Token
	refreshing *refreshCall
}

func NewDefaultTokenProvider(getenv func(string) string) *DefaultTokenProvider {
	if getenv == nil {
		getenv = os.Getenv
	}
	return &DefaultTokenProvider{
		getenv:         getenv,
		userConfigDir:  os.UserConfigDir,
		readFile:       os.ReadFile,
		runGlabStatus:  defaultRunGlabStatus,
		runGlabRefresh: defaultRunGlabRefresh,
	}
}

func (p *DefaultTokenProvider) Resolve(ctx context.Context) (Token, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.resolved {
		return p.cached, nil
	}

	tok := p.resolveUncached(ctx)
	if tok.Value != "" {
		p.cached = tok
		p.resolved = true
	}
	return tok, nil
}

// Invalidate clears any cached token so the next Resolve re-reads env/config/glab.
func (p *DefaultTokenProvider) Invalidate() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.resolved = false
	p.cached = Token{}
}

// Refresh triggers glab's OAuth2 refresh flow after an HTTP 401 and re-resolves
// the token. Concurrent callers for the same failedToken coalesce onto a single
// in-flight refresh (for both success and failure) so glab is only spawned once.
func (p *DefaultTokenProvider) Refresh(ctx context.Context, failedToken string) (Token, bool) {
	p.mu.Lock()
	if p.envToken() != "" {
		p.mu.Unlock()
		return Token{}, false
	}
	if p.resolved && p.cached.Value != "" && p.cached.Value != failedToken {
		tok := p.cached
		p.mu.Unlock()
		return tok, true
	}
	if p.refreshing != nil && p.refreshing.failedToken == failedToken {
		call := p.refreshing
		p.mu.Unlock()
		select {
		case <-call.done:
			return call.tok, call.ok
		case <-ctx.Done():
			return Token{}, false
		}
	}

	p.resolved = false
	p.cached = Token{}
	call := &refreshCall{
		failedToken: failedToken,
		done:        make(chan struct{}),
	}
	p.refreshing = call
	runGlabRefresh := p.runGlabRefresh
	p.mu.Unlock()

	var (
		tok Token
		ok  bool
	)
	if runGlabRefresh != nil && runGlabRefresh(ctx) == nil {
		if resolved := p.resolveUncached(ctx); resolved.Value != "" && resolved.Value != failedToken {
			tok = resolved
			ok = true
		}
	}

	p.mu.Lock()
	if ok {
		p.cached = tok
		p.resolved = true
	} else {
		p.cached = Token{}
		p.resolved = false
	}
	call.tok = tok
	call.ok = ok
	if p.refreshing == call {
		p.refreshing = nil
	}
	close(call.done)
	p.mu.Unlock()
	return tok, ok
}

func (p *DefaultTokenProvider) envToken() string {
	if v := p.getenv("GITLAB_TOKEN"); v != "" {
		return v
	}
	if v := p.getenv("GITLAB_ACCESS_TOKEN"); v != "" {
		return v
	}
	return p.getenv("OAUTH_TOKEN")
}

func (p *DefaultTokenProvider) resolveUncached(ctx context.Context) Token {
	if v := p.envToken(); v != "" {
		return Token{Value: v}
	}

	for _, path := range p.configPaths() {
		data, err := p.readFile(path)
		if err != nil {
			continue
		}
		if tok, ok := parseGlabConfigYAML(string(data), "gitlab.com"); ok {
			return tok
		}
	}

	out, err := p.runGlabStatus(ctx)
	if err == nil {
		if val, ok := parseGlabAuthStatusToken(out); ok {
			return Token{Value: val}
		}
	}
	return Token{}
}

func (p *DefaultTokenProvider) configPaths() []string {
	var paths []string
	seen := make(map[string]struct{}, 4)
	add := func(path string) {
		if _, dup := seen[path]; dup {
			return
		}
		seen[path] = struct{}{}
		paths = append(paths, path)
	}
	if dir := p.getenv("GLAB_CONFIG_DIR"); dir != "" {
		add(filepath.Join(dir, "config.yml"))
	}
	if xdg := p.getenv("XDG_CONFIG_HOME"); xdg != "" {
		add(filepath.Join(xdg, "glab-cli", "config.yml"))
	}
	if p.userConfigDir != nil {
		if dir, err := p.userConfigDir(); err == nil && dir != "" {
			add(filepath.Join(dir, "glab-cli", "config.yml"))
		}
	}
	if home := p.getenv("HOME"); home != "" {
		add(filepath.Join(home, ".config", "glab-cli", "config.yml"))
	}
	return paths
}

func defaultRunGlabStatus(ctx context.Context) (string, error) {
	tctx, cancel := context.WithTimeout(ctx, glabStatusTimeout)
	defer cancel()
	cmd := exec.CommandContext(tctx, "glab", "auth", "status", "-t", "--hostname", "gitlab.com")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func defaultRunGlabRefresh(ctx context.Context) error {
	tctx, cancel := context.WithTimeout(ctx, glabStatusTimeout)
	defer cancel()
	cmd := exec.CommandContext(tctx, "glab", "api", "/user", "--hostname", "gitlab.com")
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	return cmd.Run()
}

// parseGlabConfigYAML extracts hosts.<targetHost>.token using a minimal
// stdlib line parser (avoiding any external YAML dependency).
func parseGlabConfigYAML(content, targetHost string) (Token, bool) {
	var (
		inHosts          bool
		hostsChildIndent = -1
		inTargetHost     bool
		tokenVal         string
	)

	lines := strings.Split(content, "\n")
	for _, rawLine := range lines {
		line := strings.TrimRight(rawLine, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := countLeadingSpaces(line)

		if indent == 0 {
			key, _, ok := splitYAMLKeyValue(trimmed)
			inHosts = ok && unquoteYAML(key) == "hosts"
			hostsChildIndent = -1
			inTargetHost = false
			continue
		}
		if !inHosts {
			continue
		}
		if hostsChildIndent == -1 {
			hostsChildIndent = indent
		}
		if indent == hostsChildIndent {
			key, _, ok := splitYAMLKeyValue(trimmed)
			inTargetHost = ok && unquoteYAML(key) == targetHost
			continue
		}
		if indent < hostsChildIndent {
			inHosts = false
			inTargetHost = false
			continue
		}
		if !inTargetHost {
			continue
		}

		key, val, ok := splitYAMLKeyValue(trimmed)
		if !ok {
			continue
		}
		val = unquoteYAML(stripYAMLComment(val))
		if unquoteYAML(key) == "token" && !isEmptyOrRedactedToken(val) {
			tokenVal = val
		}
	}

	if tokenVal == "" {
		return Token{}, false
	}
	return Token{Value: tokenVal}, true
}

func countLeadingSpaces(s string) int {
	n := 0
	for n < len(s) && s[n] == ' ' {
		n++
	}
	return n
}

func splitYAMLKeyValue(line string) (key, val string, ok bool) {
	// Respect quotes around keys like "gitlab.com":
	if len(line) > 0 && (line[0] == '"' || line[0] == '\'') {
		q := line[0]
		end := strings.IndexByte(line[1:], q)
		if end == -1 {
			return "", "", false
		}
		rest := line[end+2:]
		colon := strings.IndexByte(rest, ':')
		if colon == -1 {
			return "", "", false
		}
		return strings.TrimSpace(line[:end+2]), strings.TrimSpace(rest[colon+1:]), true
	}
	k, v, found := strings.Cut(line, ":")
	if !found {
		return "", "", false
	}
	return strings.TrimSpace(k), strings.TrimSpace(v), true
}

func stripYAMLComment(val string) string {
	inSingle := false
	inDouble := false
	for i := 0; i < len(val); i++ {
		switch val[i] {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '#':
			if !inSingle && !inDouble && (i == 0 || val[i-1] == ' ' || val[i-1] == '\t') {
				return strings.TrimSpace(val[:i])
			}
		}
	}
	return strings.TrimSpace(val)
}

func unquoteYAML(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

func isEmptyOrRedactedToken(val string) bool {
	if val == "" || val == "null" || val == "~" || strings.EqualFold(val, "<redacted>") {
		return true
	}
	allStars := true
	for i := 0; i < len(val); i++ {
		if val[i] != '*' {
			allStars = false
			break
		}
	}
	return allStars
}

// parseGlabAuthStatusToken extracts a token from `glab auth status -t` output.
// Across glab versions the token line may be formatted as:
//   - "✓ Token: <token>"
//   - "✓ Token found: <token>"
//   - "✓ Token found in operating system keyring: <token>"
func parseGlabAuthStatusToken(output string) (string, bool) {
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimLeftFunc(strings.TrimSpace(rawLine), func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		})
		rest, ok := strings.CutPrefix(line, "Token")
		if !ok {
			continue
		}

		var after string
		if tail, hasColon := strings.CutPrefix(rest, ":"); hasColon {
			after = tail
		} else if afterFound, hasFound := strings.CutPrefix(rest, " found"); hasFound {
			if tail, hasColon := strings.CutPrefix(afterFound, ":"); hasColon {
				after = tail
			} else if strings.HasPrefix(afterFound, " ") {
				_, tail, hasColon := strings.Cut(afterFound, ":")
				if !hasColon {
					continue
				}
				after = tail
			} else {
				continue
			}
		} else {
			continue
		}

		fields := strings.Fields(after)
		if len(fields) == 0 {
			continue
		}
		candidate := fields[0]
		if isEmptyOrRedactedToken(candidate) || strings.EqualFold(candidate, "not") {
			continue
		}
		return candidate, true
	}
	return "", false
}
