package runner

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
)

func absRepo() string {
	if runtime.GOOS == "windows" {
		return "C:/Sources/repo"
	}
	return "/home/u/repo"
}

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "runner.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

var withToken = env(map[string]string{DefaultTokenEnv: "tb_secret"})

func validConfig() string {
	return `board_url = "http://192.0.2.10:1940/"
name = "ws"

[harness.claude-code]
enabled = true
allowed_tools = ["Read", "Edit"]

[harness.codex]
enabled = true

[harness.deepseek]
enabled = false

[[repo]]
path = "` + absRepo() + `"
`
}

func TestLoadConfig(t *testing.T) {
	c, err := LoadConfig(writeConfig(t, validConfig()), withToken)
	if err != nil {
		t.Fatal(err)
	}
	if c.BoardURL != "http://192.0.2.10:1940" || c.Token() != "tb_secret" || c.MaxParallel != 1 {
		t.Fatalf("%+v", c)
	}
	if hs := c.EnabledHarnesses(); len(hs) != 2 || hs[0] != domain.HarnessClaude || hs[1] != domain.HarnessCodex {
		t.Fatal(hs)
	}
	if c.Harness["claude-code"].PermissionMode != "acceptEdits" || c.Harness["codex"].Sandbox != "workspace-write" || c.Harness["deepseek"].Command != "dsh" {
		t.Fatalf("defaults: %+v", c.Harness)
	}
}

// AC-B11
func TestLoadConfigRejectsBypass(t *testing.T) {
	cases := map[string]string{
		"claude bypass": strings.Replace(validConfig(), "enabled = true\nallowed_tools", "enabled = true\npermission_mode = \"bypassPermissions\"\nallowed_tools", 1),
		"codex danger":  strings.Replace(validConfig(), "[harness.codex]\nenabled = true", "[harness.codex]\nenabled = true\nsandbox = \"danger-full-access\"", 1),
		"deepseek full": strings.Replace(validConfig(), "[harness.deepseek]\nenabled = false", "[harness.deepseek]\nenabled = true\npermission_mode = \"full-access\"", 1),
	}
	for name, body := range cases {
		if _, err := LoadConfig(writeConfig(t, body), withToken); err == nil || !strings.Contains(err.Error(), "bypass") {
			t.Errorf("%s: want bypass error, got %v", name, err)
		}
	}
}

func TestLoadConfigErrors(t *testing.T) {
	cases := map[string]string{
		"no token":      "",
		"bad url":       strings.Replace(validConfig(), "http://192.0.2.10:1940/", "ftp://x", 1),
		"unknown key":   validConfig() + "\nfoo = 1\n",
		"bad harness":   validConfig() + "\n[harness.emacs]\nenabled = true\n",
		"relative repo": strings.Replace(validConfig(), absRepo(), "repo", 1),
		"no repos":      strings.Split(validConfig(), "[[repo]]")[0],
		"claude mode":   strings.Replace(validConfig(), "enabled = true\nallowed_tools", "enabled = true\npermission_mode = \"auto\"\nallowed_tools", 1),
	}
	for name, body := range cases {
		getenv := withToken
		if name == "no token" {
			body, getenv = validConfig(), env(nil)
		}
		if _, err := LoadConfig(writeConfig(t, body), getenv); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

// AC-B2
func TestCheckTask(t *testing.T) {
	c, err := LoadConfig(writeConfig(t, validConfig()), withToken)
	if err != nil {
		t.Fatal(err)
	}
	ok := domain.Task{RepoPath: absRepo()}
	if err := c.CheckTask(ok, domain.HarnessClaude); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		if err := c.CheckTask(domain.Task{RepoPath: `c:\sources\REPO`}, domain.HarnessClaude); err != nil {
			t.Fatal("windows paths are case-insensitive", err)
		}
	}
	bad := []struct {
		task domain.Task
		h    domain.Harness
	}{
		{domain.Task{RepoPath: absRepo() + "/sub"}, domain.HarnessClaude},
		{domain.Task{RepoPath: absRepo() + "-other"}, domain.HarnessClaude},
		{domain.Task{RepoPath: ""}, domain.HarnessClaude},
		{domain.Task{RepoPath: "repo"}, domain.HarnessClaude},
		{ok, domain.HarnessDeepSeek},
	}
	for i, b := range bad {
		if err := c.CheckTask(b.task, b.h); err == nil {
			t.Errorf("case %d must be rejected", i)
		}
	}
}
