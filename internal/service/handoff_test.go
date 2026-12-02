package service

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
)

// runOnce queues, claims and finishes one run with the given outcome.
func runOnce(t *testing.T, s *Service, taskID int64, message string, events []domain.RunEvent, fin FinishInput) *domain.Run {
	t.Helper()
	ctx := context.Background()
	if message != "-" {
		if _, err := s.QueueRun(ctx, taskID, message, RunOptions{}, "web"); err != nil {
			t.Fatal(err)
		}
	}
	c, err := s.Claim(ctx, "ws", domain.Harnesses)
	if err != nil || c == nil {
		t.Fatal("claim", c, err)
	}
	if len(events) > 0 {
		if _, err := s.AppendRunEvents(ctx, c.Run.ID, "ws", events); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.FinishRun(ctx, c.Run.ID, "ws", fin); err != nil {
		t.Fatal(err)
	}
	return &c.Run
}

// AC-B16
func TestSwitchWithHandoff(t *testing.T) {
	ctx := context.Background()
	s := newSvc(t)
	task := runnable(t, s, domain.HarnessClaude)
	runOnce(t, s, task.ID, "", []domain.RunEvent{
		{Seq: 1, Kind: domain.RunEventAgentText, Payload: map[string]any{"text": "Added the parser."}},
		{Seq: 2, Kind: domain.RunEventToolCall, Payload: map[string]any{"id": "t1", "tool": "Bash", "input": `{"command":"go test ./..."}`}},
		{Seq: 3, Kind: domain.RunEventToolResult, Payload: map[string]any{"id": "t1", "is_error": true}},
	}, FinishInput{State: domain.RunWaiting, Summary: "tests fail on Windows", AgentSessionID: "claude-1"})

	run, err := s.SwitchHarness(ctx, task.ID, domain.HarnessCodex, "fix the Windows tests", SwitchOptions{}, "web")
	if err != nil {
		t.Fatal(err)
	}
	if run.Kind != domain.RunSwitch || run.Harness != domain.HarnessCodex || run.ResumeSession != "" {
		t.Fatalf("%+v", run)
	}
	for _, want := range []string{"task " + task.Key, "Add feature", "Do X", "tests fail on Windows", "Agent (claude-code): Added the parser.",
		"Bash: {\"command\":\"go test ./...\"} → error", GitStateMarker, "fix the Windows tests", "DONE:"} {
		if !strings.Contains(run.Prompt, want) {
			t.Errorf("handoff missing %q", want)
		}
	}
	d, _ := s.Get(ctx, task.ID, 0)
	if d.Harness != domain.HarnessCodex || d.Status != domain.StatusQueued {
		t.Fatalf("%+v", d.Task)
	}
	switched := false
	for _, e := range d.Events {
		if e.Kind == EventHarnessSwitched && e.Payload["from"] == "claude-code" && e.Payload["to"] == "codex" {
			switched = true
		}
	}
	if !switched {
		t.Fatal("harness_switched event missing")
	}
	if _, err := s.SwitchHarness(ctx, task.ID, domain.HarnessDeepSeek, "", SwitchOptions{}, "web"); domain.CodeOf(err) != domain.CodeValidation {
		t.Fatal("switch with an active run must be rejected", err)
	}
}

// AC-B17
func TestHandoffLimit(t *testing.T) {
	task := domain.Task{Key: "TB-1", Title: "t"}
	runs := []domain.Run{{ID: 1, Harness: domain.HarnessClaude, Summary: "keep this summary", Kind: domain.RunStart}}
	var evs []domain.RunEvent
	for i := 1; i <= 500; i++ {
		evs = append(evs, domain.RunEvent{Seq: int64(i), Kind: domain.RunEventAgentText, Payload: map[string]any{"text": strings.Repeat("x", 100) + " item " + itoa(i)}})
	}
	out := BuildHandoff(task, runs, map[int64][]domain.RunEvent{1: evs}, "", "user message stays", 8000)
	if len(out) > 8000 {
		t.Fatalf("handoff too long: %d", len(out))
	}
	for _, want := range []string{"keep this summary", "user message stays", GitStateMarker, "earlier items omitted", "item 500"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(out, " item 1\n") {
		t.Fatal("oldest items must be dropped first")
	}
}

// AC-B18
func TestGracefulSwitch(t *testing.T) {
	ctx := context.Background()
	s := newSvc(t)
	task := runnable(t, s, domain.HarnessClaude)
	runOnce(t, s, task.ID, "", nil, FinishInput{State: domain.RunDone, Summary: "first pass", AgentSessionID: "claude-1"})

	note, err := s.SwitchHarness(ctx, task.ID, domain.HarnessDeepSeek, "carry on", SwitchOptions{Graceful: true}, "web")
	if err != nil {
		t.Fatal(err)
	}
	if note.Kind != domain.RunHandoffNote || note.Harness != domain.HarnessClaude || note.ResumeSession != "claude-1" || !strings.Contains(note.Prompt, "HANDOFF:") {
		t.Fatalf("%+v", note)
	}
	runOnce(t, s, task.ID, "-", nil, FinishInput{State: domain.RunDone, Summary: "parser done, Windows paths left"})

	runs, _ := s.Runs(ctx, task.ID)
	last := runs[len(runs)-1]
	if last.Kind != domain.RunSwitch || last.Harness != domain.HarnessDeepSeek || last.State != domain.RunQueued {
		t.Fatalf("switch run must be queued after the note: %+v", last)
	}
	if !strings.Contains(last.Prompt, "parser done, Windows paths left") || !strings.Contains(last.Prompt, "carry on") {
		t.Fatal("note and message must be in the handoff")
	}
	d, _ := s.Get(ctx, task.ID, 0)
	if d.Harness != domain.HarnessDeepSeek || d.Status != domain.StatusQueued {
		t.Fatalf("%+v", d.Task)
	}

	// A failed note run still switches, without the note (separate board: one queue).
	s2 := newSvc(t)
	task2 := runnable(t, s2, domain.HarnessClaude)
	runOnce(t, s2, task2.ID, "", nil, FinishInput{State: domain.RunDone, Summary: "x", AgentSessionID: "claude-2"})
	_, _ = s2.SwitchHarness(ctx, task2.ID, domain.HarnessCodex, "", SwitchOptions{Graceful: true}, "web")
	runOnce(t, s2, task2.ID, "-", nil, FinishInput{State: domain.RunFailed, Reason: domain.ReasonTimeLimit})
	runs, _ = s2.Runs(ctx, task2.ID)
	if last := runs[len(runs)-1]; last.Kind != domain.RunSwitch || strings.Contains(last.Prompt, "Handoff note") {
		t.Fatalf("%+v", last)
	}
}

// AC-B19
func TestSwitchBackResumesPrevious(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	s := newSvc(t, WithClock(func() time.Time { now = now.Add(time.Second); return now }))
	task := runnable(t, s, domain.HarnessClaude)
	runOnce(t, s, task.ID, "", nil, FinishInput{State: domain.RunDone, Summary: "claude part", AgentSessionID: "claude-1"})
	if _, err := s.SwitchHarness(ctx, task.ID, domain.HarnessCodex, "codex please", SwitchOptions{}, "web"); err != nil {
		t.Fatal(err)
	}
	runOnce(t, s, task.ID, "-", nil, FinishInput{State: domain.RunDone, Summary: "codex part", AgentSessionID: "codex-1"})

	back, err := s.SwitchHarness(ctx, task.ID, domain.HarnessClaude, "finish it", SwitchOptions{ResumePrevious: true}, "web")
	if err != nil {
		t.Fatal(err)
	}
	if back.Kind != domain.RunResume || back.ResumeSession != "claude-1" {
		t.Fatalf("%+v", back)
	}
	if !strings.Contains(back.Prompt, "codex part") || !strings.Contains(back.Prompt, "codex please") || strings.Contains(back.Prompt, "claude part") {
		t.Fatalf("delta must contain only what happened since: %s", back.Prompt)
	}
}

func itoa(i int) string { return strconv.Itoa(i) }
