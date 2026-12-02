// Package runner executes board tasks with local harness CLIs (spec 0002 part B).
package runner

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
)

// DefaultTokenEnv holds the runner token unless token_env says otherwise.
const DefaultTokenEnv = "AI_TASK_BOARD_RUNNER_TOKEN"

// Config is the runner's local policy file (spec §6.4). The board never sees
// or changes it, except the informational lists sent at registration.
type Config struct {
	BoardURL    string                   `toml:"board_url"`
	TokenEnv    string                   `toml:"token_env"`
	Name        string                   `toml:"name"`
	MaxParallel int                      `toml:"max_parallel"`
	Harness     map[string]HarnessConfig `toml:"harness"`
	Repo        []RepoConfig             `toml:"repo"`

	token string
}

// HarnessConfig configures one harness.
type HarnessConfig struct {
	Enabled        bool     `toml:"enabled"`
	Command        string   `toml:"command"`
	PermissionMode string   `toml:"permission_mode"` // claude-code, deepseek
	AllowedTools   []string `toml:"allowed_tools"`   // claude-code
	Sandbox        string   `toml:"sandbox"`         // codex
}

// RepoConfig allowlists one repository root.
type RepoConfig struct {
	Path string `toml:"path"`
}

var defaultCommands = map[domain.Harness]string{
	domain.HarnessClaude:   "claude",
	domain.HarnessCodex:    "codex",
	domain.HarnessDeepSeek: "dsh",
}

// Permission settings the runner accepts. Anything that disables approvals or
// the sandbox entirely is refused (AC-B11).
var (
	claudeModes  = map[string]bool{"default": true, "acceptEdits": true, "plan": true}
	codexSandbox = map[string]bool{"read-only": true, "workspace-write": true}
	bannedWords  = []string{"bypass", "danger", "full-access", "full_access", "yolo", "unsafe"}
)

// LoadConfig reads and validates a runner config file.
func LoadConfig(path string, getenv func(string) string) (*Config, error) {
	var c Config
	md, err := toml.DecodeFile(path, &c)
	if err != nil {
		return nil, fmt.Errorf("read runner config: %w", err)
	}
	if und := md.Undecoded(); len(und) > 0 {
		keys := make([]string, len(und))
		for i, k := range und {
			keys[i] = k.String()
		}
		return nil, fmt.Errorf("runner config: unknown keys: %s", strings.Join(keys, ", "))
	}
	if err := c.normalize(getenv); err != nil {
		return nil, fmt.Errorf("runner config: %w", err)
	}
	return &c, nil
}

func (c *Config) normalize(getenv func(string) string) error {
	c.BoardURL = strings.TrimRight(strings.TrimSpace(c.BoardURL), "/")
	u, err := url.Parse(c.BoardURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("board_url must be an http(s) URL, got %q", c.BoardURL)
	}
	if c.TokenEnv == "" {
		c.TokenEnv = DefaultTokenEnv
	}
	c.token = strings.TrimSpace(getenv(c.TokenEnv))
	if c.token == "" {
		return fmt.Errorf("runner token is empty: set %s", c.TokenEnv)
	}
	if c.Name == "" {
		if h, err := os.Hostname(); err == nil {
			c.Name = h
		}
	}
	if c.MaxParallel == 0 {
		c.MaxParallel = 1
	}
	if c.MaxParallel < 1 || c.MaxParallel > 8 {
		return errors.New("max_parallel must be between 1 and 8")
	}

	if len(c.Harness) == 0 {
		return errors.New("no [harness.*] sections")
	}
	for name, h := range c.Harness {
		hn := domain.Harness(name)
		if !hn.Valid() {
			return fmt.Errorf("unknown harness %q (supported: claude-code, codex, deepseek)", name)
		}
		if h.Command == "" {
			h.Command = defaultCommands[hn]
		}
		if err := checkPermissions(hn, &h); err != nil {
			return err
		}
		c.Harness[name] = h
	}
	if len(c.EnabledHarnesses()) == 0 {
		return errors.New("no harness is enabled")
	}

	if len(c.Repo) == 0 {
		return errors.New("no [[repo]] entries: list the repositories this runner may work in")
	}
	for i, r := range c.Repo {
		p := strings.TrimSpace(r.Path)
		if !filepath.IsAbs(filepath.FromSlash(p)) {
			return fmt.Errorf("repo path must be absolute: %q", r.Path)
		}
		c.Repo[i].Path = filepath.Clean(filepath.FromSlash(p))
	}
	return nil
}

func checkPermissions(h domain.Harness, c *HarnessConfig) error {
	for _, v := range []string{c.PermissionMode, c.Sandbox} {
		lv := strings.ToLower(v)
		for _, w := range bannedWords {
			if strings.Contains(lv, w) {
				return fmt.Errorf("harness %s: %q disables safety checks; the runner refuses bypass modes", h, v)
			}
		}
	}
	switch h {
	case domain.HarnessClaude:
		if c.PermissionMode == "" {
			c.PermissionMode = "acceptEdits"
		}
		if !claudeModes[c.PermissionMode] {
			return fmt.Errorf("harness claude-code: permission_mode must be default, acceptEdits or plan, got %q", c.PermissionMode)
		}
	case domain.HarnessCodex:
		if c.Sandbox == "" {
			c.Sandbox = "workspace-write"
		}
		if !codexSandbox[c.Sandbox] {
			return fmt.Errorf("harness codex: sandbox must be read-only or workspace-write, got %q", c.Sandbox)
		}
	case domain.HarnessDeepSeek:
		if c.PermissionMode == "" {
			c.PermissionMode = "workspace-write"
		}
	}
	return nil
}

// Token returns the runner token read from the environment.
func (c *Config) Token() string { return c.token }

// EnabledHarnesses lists enabled harnesses in a stable order.
func (c *Config) EnabledHarnesses() []domain.Harness {
	var out []domain.Harness
	for name, h := range c.Harness {
		if h.Enabled {
			out = append(out, domain.Harness(name))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// RepoPaths lists allowlisted repositories.
func (c *Config) RepoPaths() []string {
	out := make([]string, len(c.Repo))
	for i, r := range c.Repo {
		out[i] = filepath.ToSlash(r.Path)
	}
	return out
}

// CheckTask enforces the local policy for a claimed task (AC-B2).
func (c *Config) CheckTask(t domain.Task, h domain.Harness) error {
	hc, ok := c.Harness[string(h)]
	if !ok || !hc.Enabled {
		return fmt.Errorf("harness %s is not enabled on runner %s", h, c.Name)
	}
	if !c.repoAllowed(t.RepoPath) {
		return fmt.Errorf("repository %q is not in the allowlist of runner %s", t.RepoPath, c.Name)
	}
	return nil
}

func (c *Config) repoAllowed(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" || !filepath.IsAbs(filepath.FromSlash(p)) {
		return false
	}
	want := normPath(filepath.Clean(filepath.FromSlash(p)))
	for _, r := range c.Repo {
		if normPath(r.Path) == want {
			return true
		}
	}
	return false
}

func normPath(p string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(p)
	}
	return p
}
