package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
)

func taskWith(t *testing.T, r *Repo, h domain.Harness, runner string) *domain.Task {
	t.Helper()
	task := newTask("run me")
	task.Harness, task.Runner = h, runner
	if err := r.InsertTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	return task
}

func TestTaskRunFields(t *testing.T) {
	ctx := context.Background()
	r := openTemp(t).Repo()
	budget := 2.5
	task := newTask("x")
	task.Harness, task.BaseBranch, task.Model, task.MaxBudgetUSD, task.Summary = domain.HarnessCodex, "develop", "o4", &budget, "did it"
	if err := r.InsertTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	got, _ := r.GetTask(ctx, task.ID)
	if got.Harness != domain.HarnessCodex || got.MaxMinutes != 30 || got.MaxBudgetUSD == nil || *got.MaxBudgetUSD != 2.5 || got.Summary != "did it" {
		t.Fatalf("%+v", got)
	}
	got.Status = domain.StatusQueued
	if err := r.UpdateTask(ctx, got); err != nil {
		t.Fatal("queued status must be accepted by schema", err)
	}
}

func TestClaim(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t)
	r := s.Repo()
	now := time.Now().UTC()
	claude := taskWith(t, r, domain.HarnessClaude, "")
	pinned := taskWith(t, r, domain.HarnessCodex, "laptop")

	for _, task := range []*domain.Task{claude, pinned} {
		if err := r.CreateRun(ctx, &domain.Run{TaskID: task.ID, Kind: domain.RunStart, Harness: task.Harness, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	claim := func(runner string, hs ...domain.Harness) *domain.Run {
		var run *domain.Run
		if err := s.InTx(ctx, func(r *Repo) error {
			var err error
			run, err = r.ClaimNext(ctx, runner, hs, now.Add(time.Minute))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return run
	}
	if run := claim("ws", domain.HarnessCodex); run != nil {
		t.Fatal("task pinned to laptop must not go to ws", run)
	}
	run := claim("ws", domain.HarnessClaude, domain.HarnessCodex)
	if run == nil || run.TaskID != claude.ID || run.State != domain.RunClaimed || run.RunnerName != "ws" {
		t.Fatalf("%+v", run)
	}
	if again := claim("other", domain.HarnessClaude); again != nil {
		t.Fatal("claimed run must not be claimed twice")
	}
	if run := claim("laptop", domain.HarnessCodex); run == nil || run.TaskID != pinned.ID {
		t.Fatal("pinned runner must get its task")
	}

	// Lease and stop.
	if stop, err := r.ExtendLease(ctx, run.ID, "ws", now.Add(2*time.Minute)); err != nil || stop {
		t.Fatal(stop, err)
	}
	if _, err := r.ExtendLease(ctx, run.ID, "intruder", now); !errors.Is(err, ErrRunNotFound) {
		t.Fatal("other runner must not extend", err)
	}
	if err := r.MarkRunning(ctx, run.ID, "ws", now); err != nil {
		t.Fatal(err)
	}
	if err := r.RequestStop(ctx, run.ID, now); err != nil {
		t.Fatal(err)
	}
	if stop, _ := r.ExtendLease(ctx, run.ID, "ws", now.Add(2*time.Minute)); !stop {
		t.Fatal("stop flag must be returned")
	}
	active, _ := r.ActiveRun(ctx, claude.ID)
	if active == nil || active.ID != run.ID {
		t.Fatal("active run", active)
	}

	// Expiry.
	expired, _ := r.ExpiredRuns(ctx, now.Add(10*time.Minute))
	if len(expired) != 2 {
		t.Fatalf("expired: %d", len(expired))
	}

	// Finish.
	run.State, run.Summary, run.AgentSessionID = domain.RunStopped, "stopped by user", "sess-1"
	if err := r.FinishRun(ctx, run, now); err != nil {
		t.Fatal(err)
	}
	if err := r.FinishRun(ctx, run, now); !errors.Is(err, ErrRunNotFound) {
		t.Fatal("finishing twice must fail", err)
	}
	got, _ := r.GetRun(ctx, run.ID)
	if got.State != domain.RunStopped || got.FinishedAt == nil || got.LeaseUntil != nil || got.AgentSessionID != "sess-1" {
		t.Fatalf("%+v", got)
	}
	if a, _ := r.ActiveRun(ctx, claude.ID); a != nil {
		t.Fatal("no active run after finish")
	}
}

func TestStopQueuedRun(t *testing.T) {
	ctx := context.Background()
	r := openTemp(t).Repo()
	task := taskWith(t, r, domain.HarnessDeepSeek, "")
	run := &domain.Run{TaskID: task.ID, Kind: domain.RunStart, Harness: domain.HarnessDeepSeek, CreatedAt: time.Now()}
	if err := r.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err := r.RequestStop(ctx, run.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	got, _ := r.GetRun(ctx, run.ID)
	if got.State != domain.RunStopped {
		t.Fatal("queued run must stop immediately", got.State)
	}
}

func TestRunEventsIdempotent(t *testing.T) {
	ctx := context.Background()
	r := openTemp(t).Repo()
	task := taskWith(t, r, domain.HarnessClaude, "")
	run := &domain.Run{TaskID: task.ID, Kind: domain.RunStart, Harness: domain.HarnessClaude, CreatedAt: time.Now()}
	_ = r.CreateRun(ctx, run)
	batch := []domain.RunEvent{
		{RunID: run.ID, Seq: 1, Kind: domain.RunEventAgentText, Payload: map[string]any{"text": "hi"}, CreatedAt: time.Now()},
		{RunID: run.ID, Seq: 2, Kind: domain.RunEventToolCall, Payload: map[string]any{"tool": "Bash"}, CreatedAt: time.Now()},
	}
	if n, err := r.AppendRunEvents(ctx, batch); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	if n, _ := r.AppendRunEvents(ctx, batch); n != 0 {
		t.Fatal("resent batch must be ignored", n)
	}
	ev, _ := r.ListRunEvents(ctx, run.ID, 1, 0)
	if len(ev) != 1 || ev[0].Seq != 2 || ev[0].Payload["tool"] != "Bash" {
		t.Fatalf("%+v", ev)
	}
}

func TestRunnersAndAgentSessions(t *testing.T) {
	ctx := context.Background()
	r := openTemp(t).Repo()
	now := time.Now().UTC()
	info := domain.RunnerInfo{Name: "ws", Version: "0.2", OS: "windows", Harnesses: []domain.Harness{domain.HarnessClaude}, Repos: []string{"C:/x"}, LastSeen: now}
	if err := r.UpsertRunner(ctx, info); err != nil {
		t.Fatal(err)
	}
	info.Version = "0.3"
	_ = r.UpsertRunner(ctx, info)
	list, _ := r.ListRunners(ctx)
	if len(list) != 1 || list[0].Version != "0.3" || list[0].Harnesses[0] != domain.HarnessClaude {
		t.Fatalf("%+v", list)
	}

	task := taskWith(t, r, domain.HarnessClaude, "")
	_ = r.UpsertAgentSession(ctx, domain.AgentSession{TaskID: task.ID, Harness: domain.HarnessClaude, SessionID: "a", CreatedAt: now, LastUsedAt: now})
	_ = r.UpsertAgentSession(ctx, domain.AgentSession{TaskID: task.ID, Harness: domain.HarnessCodex, SessionID: "b", CreatedAt: now, LastUsedAt: now.Add(time.Minute)})
	ss, _ := r.ListAgentSessions(ctx, task.ID)
	if len(ss) != 2 || ss[0].SessionID != "b" {
		t.Fatalf("%+v", ss)
	}
}
