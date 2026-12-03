package runner

import (
	"bufio"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
)

func parseFile(t *testing.T, h domain.Harness, name string) ([]FeedItem, Outcome) {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	p, err := NewParser(h)
	if err != nil {
		t.Fatal(err)
	}
	var items []FeedItem
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 10*1024*1024)
	for sc.Scan() {
		items = append(items, p.Feed(sc.Bytes())...)
	}
	return items, p.Outcome()
}

func kinds(items []FeedItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Kind
	}
	return out
}

// AC-B5 with claude-code output.
func TestClaudeParser(t *testing.T) {
	items, out := parseFile(t, domain.HarnessClaude, "claude_done.jsonl")
	want := []string{"agent_text", "tool_call", "file_change", "tool_result", "tool_call", "tool_result", "agent_text", "result"}
	if !slices.Equal(kinds(items), want) {
		t.Fatalf("kinds %v", kinds(items))
	}
	if out.SessionID != "11111111-2222-4333-8444-555555555555" || out.CostUSD == nil || *out.CostUSD != 0.0421 || out.IsError {
		t.Fatalf("%+v", out)
	}
	if items[5].Payload["output"] != "ok  example 0.1s" {
		t.Fatal("tool result text blocks must be joined", items[5].Payload)
	}
	state, reason, summary := Verdict(out)
	if state != domain.RunDone || reason != "" || summary != "Added the function and tests pass." {
		t.Fatal(state, reason, summary)
	}
}

func TestClaudeAuthError(t *testing.T) {
	_, out := parseFile(t, domain.HarnessClaude, "claude_auth_error.jsonl")
	state, reason, summary := Verdict(out)
	if state != domain.RunFailed || reason != domain.ReasonHarnessError || !strings.Contains(summary, "OAuth") {
		t.Fatal(state, reason, summary)
	}
}

// AC-B6 / AC-B12 with codex output.
func TestCodexParser(t *testing.T) {
	items, out := parseFile(t, domain.HarnessCodex, "codex_question.jsonl")
	want := []string{"tool_call", "tool_result", "file_change", "agent_text", "result"}
	if !slices.Equal(kinds(items), want) {
		t.Fatalf("kinds %v", kinds(items))
	}
	if out.SessionID != "01a2377e-74b9-73a1-a360-10e890a40f5e" {
		t.Fatal(out.SessionID)
	}
	state, _, summary := Verdict(out)
	if state != domain.RunWaiting || summary != "Should the cache be in Redis or in memory?" {
		t.Fatal(state, summary)
	}

	_, out = parseFile(t, domain.HarnessCodex, "codex_model_error.jsonl")
	if state, reason, _ := Verdict(out); state != domain.RunFailed || reason != domain.ReasonHarnessError || !strings.Contains(out.ErrorText, "not supported") {
		t.Fatal(state, reason, out)
	}
}

// AC-B15 with a recorded dsh stream (missing API key).
func TestDeepSeekParser(t *testing.T) {
	items, out := parseFile(t, domain.HarnessDeepSeek, "dsh_error.jsonl")
	if out.SessionID != "session-47f2f11a-b360-4cf3-b1bc-5ccb5dc7c7e2" || !out.IsError || !strings.Contains(out.ErrorText, "DEEPSEEK_API_KEY") {
		t.Fatalf("%+v", out)
	}
	if !slices.Contains(kinds(items), "error") || kinds(items)[len(items)-1] != "result" {
		t.Fatal(kinds(items))
	}
	if state, _, _ := Verdict(out); state != domain.RunFailed {
		t.Fatal(state)
	}

	p, _ := NewParser(domain.HarnessDeepSeek)
	p.Feed([]byte(`{"type":"session","sessionId":"session-x"}`))
	got := p.Feed([]byte(`{"type":"tool_call","name":"shell","input":{"command":"ls"}}`))
	got = append(got, p.Feed([]byte(`{"type":"tool_result","output":"a.txt"}`))...)
	got = append(got, p.Feed([]byte(`{"type":"assistant_message","text":"DONE: listed"}`))...)
	got = append(got, p.Feed([]byte(`{"type":"final","sessionId":"session-x","reason":{"kind":"completed"}}`))...)
	if !slices.Equal(kinds(got), []string{"tool_call", "tool_result", "agent_text", "result"}) {
		t.Fatal(kinds(got))
	}
	if state, _, summary := Verdict(p.Outcome()); state != domain.RunDone || summary != "listed" {
		t.Fatal(state, summary)
	}
}

func TestVerdict(t *testing.T) {
	cases := []struct {
		text    string
		state   domain.RunState
		summary string
	}{
		{"work\n**DONE:** shipped it", domain.RunDone, "shipped it"},
		{"QUESTION: which branch?\nmain or develop", domain.RunWaiting, "which branch?\nmain or develop"},
		{"DONE: first\nQUESTION: second", domain.RunWaiting, "second"},
		{"I think we are done", domain.RunWaiting, "Agent ended without a result marker"},
	}
	for _, c := range cases {
		state, _, summary := Verdict(Outcome{FinalText: c.text})
		if state != c.state || summary != c.summary {
			t.Errorf("%q: %s %q", c.text, state, summary)
		}
	}
}

func TestBuildInvocation(t *testing.T) {
	wt := &Worktree{Path: "/r/.ai-task-board/worktrees/TB-1", Repo: "/r"}
	budget := 2.0
	inv, err := BuildInvocation(HarnessConfig{Command: "claude", PermissionMode: "acceptEdits", AllowedTools: []string{"Read", "Bash(go test:*)"}},
		RunSpec{Harness: domain.HarnessClaude, Prompt: "p", Worktree: wt, MaxBudgetUSD: &budget, Model: "m1"})
	if err != nil || inv.NewSessionID == "" || inv.Stdin != "p" || inv.Dir != wt.Path {
		t.Fatal(inv, err)
	}
	args := strings.Join(inv.Args, " ")
	for _, want := range []string{"-p --output-format stream-json --verbose", "--permission-mode acceptEdits", "--session-id " + inv.NewSessionID, "--allowedTools Read,Bash(go test:*)", "--max-budget-usd 2", "--model m1"} {
		if !strings.Contains(args, want) {
			t.Errorf("claude args missing %q: %s", want, args)
		}
	}
	inv, _ = BuildInvocation(HarnessConfig{Command: "claude", PermissionMode: "plan"}, RunSpec{Harness: domain.HarnessClaude, ResumeSession: "s1", Worktree: wt})
	if !slices.Contains(inv.Args, "--resume") || inv.NewSessionID != "" {
		t.Fatal(inv.Args)
	}

	inv, _ = BuildInvocation(HarnessConfig{Command: "codex", Sandbox: "workspace-write"}, RunSpec{Harness: domain.HarnessCodex, Worktree: wt, GitCommonDir: "/r/.git"})
	if got := strings.Join(inv.Args, " "); got != "exec --json -C "+wt.Path+" --sandbox workspace-write --add-dir /r/.git -" {
		t.Fatal(got)
	}
	inv, _ = BuildInvocation(HarnessConfig{Command: "codex", Sandbox: "workspace-write"}, RunSpec{Harness: domain.HarnessCodex, Worktree: wt, ResumeSession: "th1"})
	if got := strings.Join(inv.Args, " "); got != "exec resume th1 --json -" {
		t.Fatal(got)
	}

	inv, _ = BuildInvocation(HarnessConfig{Command: "dsh", PermissionMode: "workspace-write"}, RunSpec{Harness: domain.HarnessDeepSeek, Worktree: wt, ResumeSession: "session-1", GitCommonDir: "/r/.git"})
	got := strings.Join(inv.Args, " ")
	for _, want := range []string{"--profile headless --json", "--approval-policy never", "--session-id session-1", "--add-dir"} {
		if !strings.Contains(got, want) {
			t.Errorf("dsh args missing %q: %s", want, got)
		}
	}
	if inv.Args[len(inv.Args)-1] != "-" {
		t.Fatal("prompt must come from stdin")
	}
}

func TestHandoffNote(t *testing.T) {
	if got := HandoffNote("thinking...\nHANDOFF: parser done\nleft: windows"); got != "parser done\nleft: windows" {
		t.Fatal(got)
	}
	if got := HandoffNote("  plain note "); got != "plain note" {
		t.Fatal(got)
	}
}
