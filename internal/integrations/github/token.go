package github

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const ghTokenTimeout = 5 * time.Second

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

// DefaultTokenProvider resolves a github.com token without spawning gh when possible,
// following gh's precedence:
//  1. GH_TOKEN
//  2. GITHUB_TOKEN
//  3. gh/hosts.yml ($GH_CONFIG_DIR, $XDG_CONFIG_HOME, os.UserConfigDir, or $HOME/.config)
//  4. Cached one-time fallback: `gh auth token --hostname github.com`
type DefaultTokenProvider struct {
	getenv        func(string) string
	userConfigDir func() (string, error)
	readFile      func(string) ([]byte, error)
	runGhToken    func(ctx context.Context) (string, error)

	mu       sync.Mutex
	resolved bool
	cached   Token
}

func NewDefaultTokenProvider(getenv func(string) string) *DefaultTokenProvider {
	if getenv == nil {
		getenv = os.Getenv
	}
	return &DefaultTokenProvider{
		getenv:        getenv,
		userConfigDir: os.UserConfigDir,
		readFile:      os.ReadFile,
		runGhToken:    defaultRunGhToken,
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

// Invalidate clears any cached token so the next Resolve re-reads env/config/gh.
func (p *DefaultTokenProvider) Invalidate() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.resolved = false
	p.cached = Token{}
}

func (p *DefaultTokenProvider) resolveUncached(ctx context.Context) Token {
	if v := p.getenv("GH_TOKEN"); v != "" {
		return Token{Value: v}
	}
	if v := p.getenv("GITHUB_TOKEN"); v != "" {
		return Token{Value: v}
	}

	for _, path := range p.configPaths() {
		data, err := p.readFile(path)
		if err != nil {
			continue
		}
		if tok, ok := parseGhHostsYAML(string(data), "github.com"); ok {
			return tok
		}
	}

	if p.runGhToken != nil {
		if out, err := p.runGhToken(ctx); err == nil {
			val := strings.TrimSpace(out)
			if !isEmptyOrRedactedToken(val) {
				return Token{Value: val}
			}
		}
	}
	return Token{}
}

func (p *DefaultTokenProvider) configPaths() []string {
	if dir := p.getenv("GH_CONFIG_DIR"); dir != "" {
		return []string{filepath.Join(dir, "hosts.yml")}
	}
	var paths []string
	seen := make(map[string]struct{}, 3)
	add := func(path string) {
		if _, dup := seen[path]; dup {
			return
		}
		seen[path] = struct{}{}
		paths = append(paths, path)
	}
	if xdg := p.getenv("XDG_CONFIG_HOME"); xdg != "" {
		add(filepath.Join(xdg, "gh", "hosts.yml"))
	}
	if p.userConfigDir != nil {
		if dir, err := p.userConfigDir(); err == nil && dir != "" {
			add(filepath.Join(dir, "gh", "hosts.yml"))
		}
	}
	if home := p.getenv("HOME"); home != "" {
		add(filepath.Join(home, ".config", "gh", "hosts.yml"))
	}
	return paths
}

func defaultRunGhToken(ctx context.Context) (string, error) {
	tctx, cancel := context.WithTimeout(ctx, ghTokenTimeout)
	defer cancel()
	cmd := exec.CommandContext(tctx, "gh", "auth", "token", "--hostname", "github.com")
	out, err := cmd.Output()
	return string(out), err
}

// parseGhHostsYAML extracts oauth_token for targetHost from gh's hosts.yml,
// supporting both flat (<host>.oauth_token) and multi-account (<host>.users.<user>.oauth_token) layouts.
func parseGhHostsYAML(content, targetHost string) (Token, bool) {
	var (
		inTargetHost     bool
		hostChildIndent  = -1
		inUsers          bool
		usersChildIndent = -1
		currentUser      string
		directToken      string
		activeUser       string
		userTokens       = make(map[string]string)
	)

	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimRight(rawLine, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := countLeadingSpaces(line)

		if indent == 0 {
			key, _, ok := splitYAMLKeyValue(trimmed)
			inTargetHost = ok && unquoteYAML(key) == targetHost
			hostChildIndent = -1
			inUsers = false
			usersChildIndent = -1
			currentUser = ""
			continue
		}
		if !inTargetHost {
			continue
		}
		if hostChildIndent == -1 {
			hostChildIndent = indent
		}
		if indent == hostChildIndent {
			inUsers = false
			usersChildIndent = -1
			currentUser = ""
			key, val, ok := splitYAMLKeyValue(trimmed)
			if !ok {
				continue
			}
			k := unquoteYAML(key)
			v := unquoteYAML(stripYAMLComment(val))
			switch k {
			case "oauth_token":
				if !isEmptyOrRedactedToken(v) {
					directToken = v
				}
			case "user":
				activeUser = v
			case "users":
				inUsers = true
			}
			continue
		}
		if !inUsers {
			continue
		}

		if usersChildIndent == -1 {
			usersChildIndent = indent
		}
		if indent == usersChildIndent {
			key, _, ok := splitYAMLKeyValue(trimmed)
			if ok {
				currentUser = unquoteYAML(key)
			} else {
				currentUser = ""
			}
			continue
		}
		if indent > usersChildIndent && currentUser != "" {
			key, val, ok := splitYAMLKeyValue(trimmed)
			if !ok {
				continue
			}
			if unquoteYAML(key) == "oauth_token" {
				v := unquoteYAML(stripYAMLComment(val))
				if !isEmptyOrRedactedToken(v) {
					userTokens[currentUser] = v
				}
			}
		}
	}

	if directToken != "" {
		return Token{Value: directToken}, true
	}
	if activeUser != "" {
		if tok := userTokens[activeUser]; tok != "" {
			return Token{Value: tok}, true
		}
		// Never fall back to another account's plaintext token when the active user's token is in the keyring.
		return Token{}, false
	}
	if len(userTokens) == 1 {
		for _, tok := range userTokens {
			return Token{Value: tok}, true
		}
	}
	return Token{}, false
}

func countLeadingSpaces(s string) int {
	n := 0
	for n < len(s) && s[n] == ' ' {
		n++
	}
	return n
}

func splitYAMLKeyValue(line string) (key, val string, ok bool) {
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
