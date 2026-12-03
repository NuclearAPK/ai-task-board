package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
)

func runnable(t *testing.T, s *Service, h domain.Harness) *domain.Task {
	t.Helper()
	task, err := s.Create(context.Background(), CreateInput{Title: "Add feature", Description: "Do X", RepoPath: "C:/repo"}, "test")
	if err != nil {
		t.Fatal(err)
	}
	task, err = s.SetRunSettings(context.Background(), task.ID, RunSettings{Harness: &h}, "test")
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func TestQueueClaimFinish(t *testing.T) {
	ctx := context.Background()
	s := newSvc(t)
	task := runnable(t, s, domain.HarnessClaude)

	run, err := s.QueueRun(ctx, task.ID, "", RunOptions{}, "web")
	if err != nil {
		t.Fatal(err)
	}
	if run.Kind != domain.RunStart || !strings.Contains(run.Prompt, "Task TB-1: Add feature") || !strings.Contains(run.Prompt, "DONE:") {
		t.Fatalf("%+v", run)
	}
	got, _ := s.Get(ctx, task.ID, 1)
	if got.Status != domain.StatusQueued {
		t.Fatal("task must be queued", got.Status)
	}
	if _, err := s.QueueRun(ctx, task.ID, "", RunOptions{}, "web"); domain.CodeOf(err) != domain.CodeValidation {
		t.Fatal("second active run must be rejected", err)
	}

	if c, _ := s.Claim(ctx, "ws", []domain.Harness{domain.HarnessCodex}); c != nil {
		t.Fatal("codex runner must not claim a claude run")
	}
	c, err := s.Claim(ctx, "ws", []domain.Harness{domain.HarnessClaude})
	if err != nil || c == nil || c.Run.ID != run.ID || c.Task.Status != domain.StatusInProgress {
		t.Fatal(c, err)
	}

	if stop, err := s.Heartbeat(ctx, run.ID, "ws"); err != nil || stop {
		t.Fatal(stop, err)
	}
	if n, err := s.AppendRunEvents(ctx, run.ID, "ws", []domain.RunEvent{{Seq: 1, Kind: domain.RunEventAgentText, Payload: map[string]any{"text": "working"}}}); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if _, err := s.AppendRunEvents(ctx, run.ID, "other", []domain.RunEvent{{Seq: 2, Kind: "x"}}); err == nil {
		t.Fatal("other runner must not append")
	}

	// AC-B5
	if err := s.FinishRun(ctx, run.ID, "ws", FinishInput{State: domain.RunDone, Summary: "implemented X", AgentSessionID: "sess-1"}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(ctx, task.ID, 0)
	if got.Status != domain.StatusDone || got.Summary != "implemented X" {
		t.Fatalf("%+v", got.Task)
	}

	// AC-B7: reply resumes the same session.
	if _, err := s.QueueRun(ctx, task.ID, "", RunOptions{}, "web"); domain.CodeOf(err) != domain.CodeValidation {
		t.Fatal("resume without message must be rejected", err)
	}
	resume, err := s.QueueRun(ctx, task.ID, "also handle Y", RunOptions{}, "web")
	if err != nil || resume.Kind != domain.RunResume || resume.ResumeSession != "sess-1" || !strings.Contains(resume.Prompt, "also handle Y") {
		t.Fatalf("%+v %v", resume, err)
	}
	c, _ = s.Claim(ctx, "ws", []domain.Harness{domain.HarnessClaude})
	// AC-B6
	if err := s.FinishRun(ctx, c.Run.ID, "ws", FinishInput{State: domain.RunWaiting, Summary: "which DB?"}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(ctx, task.ID, 0)
	if got.Status != domain.StatusWaiting || got.Summary != "which DB?" {
		t.Fatalf("%+v", got.Task)
	}

	// New session option.
	fresh, _ := s.QueueRun(ctx, task.ID, "start over", RunOptions{NewSession: true}, "web")
	if fresh.Kind != domain.RunStart || fresh.ResumeSession != "" {
		t.Fatalf("%+v", fresh)
	}
}

func TestSetRunSettings(t *testing.T) {
	ctx := context.Background()
	s := newSvc(t)
	task := runnable(t, s, domain.HarnessCodex)
	bad := domain.Harness("emacs")
	if _, err := s.SetRunSettings(ctx, task.ID, RunSettings{Harness: &bad}, "t"); domain.CodeOf(err) != domain.CodeValidation {
		t.Fatal(err)
	}
	mins, budget, zero := 5, 1.5, 0.0
	got, err := s.SetRunSettings(ctx, task.ID, RunSettings{MaxMinutes: &mins, MaxBudgetUSD: &budget}, "t")
	if err != nil || got.MaxMinutes != 5 || *got.MaxBudgetUSD != 1.5 {
		t.Fatal(got, err)
	}
	got, _ = s.SetRunSettings(ctx, task.ID, RunSettings{MaxBudgetUSD: &zero}, "t")
	if got.MaxBudgetUSD != nil {
		t.Fatal("zero must clear the budget")
	}
	tooLong := 5000
	if _, err := s.SetRunSettings(ctx, task.ID, RunSettings{MaxMinutes: &tooLong}, "t"); domain.CodeOf(err) != domain.CodeValidation {
		t.Fatal(err)
	}
}

func TestQueueValidation(t *testing.T) {
	ctx := context.Background()
	s := newSvc(t)
	manual, _ := s.Create(ctx, CreateInput{Title: "manual"}, "t")
	if _, err := s.QueueRun(ctx, manual.ID, "", RunOptions{}, "web"); domain.CodeOf(err) != domain.CodeValidation {
		t.Fatal("task without harness must not run", err)
	}
	if err := s.FinishRun(ctx, 1, "ws", FinishInput{State: domain.RunRunning}); domain.CodeOf(err) != domain.CodeValidation {
		t.Fatal("non-terminal finish state must be rejected", err)
	}
}

// AC-B9
func TestReapExpired(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	s := newSvc(t, WithClock(func() time.Time { return now }))
	task := runnable(t, s, domain.HarnessCodex)
	run, _ := s.QueueRun(ctx, task.ID, "", RunOptions{}, "web")
	if _, err := s.Claim(ctx, "ws", []domain.Harness{domain.HarnessCodex}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(LeaseDuration + time.Second)
	n, err := s.ReapExpired(ctx)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	r, _ := s.store.Repo().GetRun(ctx, run.ID)
	got, _ := s.Get(ctx, task.ID, 0)
	if r.State != domain.RunFailed || r.Reason != domain.ReasonRunnerLost || got.Status != domain.StatusWaiting {
		t.Fatalf("run %+v task %s", r, got.Status)
	}
}

func TestStopRun(t *testing.T) {
	ctx := context.Background()
	s := newSvc(t)
	task := runnable(t, s, domain.HarnessDeepSeek)
	if err := s.StopRun(ctx, task.ID, "web"); domain.CodeOf(err) != domain.CodeValidation {
		t.Fatal("no active run", err)
	}
	run, _ := s.QueueRun(ctx, task.ID, "", RunOptions{}, "web")
	_, _ = s.Claim(ctx, "ws", []domain.Harness{domain.HarnessDeepSeek})
	if err := s.StopRun(ctx, task.ID, "web"); err != nil {
		t.Fatal(err)
	}
	if stop, _ := s.Heartbeat(ctx, run.ID, "ws"); !stop {
		t.Fatal("runner must see the stop request")
	}
}
