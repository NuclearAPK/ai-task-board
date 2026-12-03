package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
	"github.com/NuclearAPK/ai-task-board/internal/store"
)

// LeaseDuration is how long a claim lives without a heartbeat (spec §6.2).
const LeaseDuration = 60 * time.Second

// Task event kinds for runs.
const (
	EventRunQueued   domain.EventKind = "run_queued"
	EventRunClaimed  domain.EventKind = "run_claimed"
	EventRunFinished domain.EventKind = "run_finished"
)

// AgentContract is appended to every prompt (spec §6.5).
const AgentContract = `--- ai-task-board contract ---
- Work only in the current directory (a git worktree for this task) and commit your work to the current branch.
- Do not wait for interactive input; nobody can answer prompts during this run.
- End every run with a final message that starts with exactly one of:
  DONE: <summary of what was done>
  QUESTION: <what you need from the user>`

// RunSettings changes a task's run settings; nil fields stay unchanged.
type RunSettings struct {
	Harness      *domain.Harness `json:"harness,omitempty"`
	Runner       *string         `json:"runner,omitempty"`
	BaseBranch   *string         `json:"base_branch,omitempty"`
	Model        *string         `json:"model,omitempty"`
	MaxMinutes   *int            `json:"max_minutes,omitempty"`
	MaxBudgetUSD *float64        `json:"max_budget_usd,omitempty"` // 0 clears the limit
}

// SetRunSettings updates run settings of a task.
func (s *Service) SetRunSettings(ctx context.Context, id int64, in RunSettings, actor string) (*domain.Task, error) {
	var out *domain.Task
	err := s.store.InTx(ctx, func(r *store.Repo) error {
		t, err := r.GetTask(ctx, id)
		if err != nil {
			return err
		}
		changed := map[string]any{}
		if in.Harness != nil && *in.Harness != t.Harness {
			t.Harness, changed["harness"] = *in.Harness, string(*in.Harness)
		}
		setStr := func(name string, dst, v *string) {
			if v != nil && strings.TrimSpace(*v) != *dst {
				*dst = strings.TrimSpace(*v)
				changed[name] = *dst
			}
		}
		setStr("runner", &t.Runner, in.Runner)
		setStr("base_branch", &t.BaseBranch, in.BaseBranch)
		setStr("model", &t.Model, in.Model)
		if in.MaxMinutes != nil && *in.MaxMinutes != t.MaxMinutes {
			t.MaxMinutes, changed["max_minutes"] = *in.MaxMinutes, *in.MaxMinutes
		}
		if in.MaxBudgetUSD != nil {
			if *in.MaxBudgetUSD == 0 {
				t.MaxBudgetUSD = nil
			} else {
				v := *in.MaxBudgetUSD
				t.MaxBudgetUSD = &v
			}
			changed["max_budget_usd"] = *in.MaxBudgetUSD
		}
		if err := t.Validate(); err != nil {
			return err
		}
		out = t
		if len(changed) == 0 {
			return nil
		}
		t.UpdatedAt = s.now()
		if err := r.UpdateTask(ctx, t); err != nil {
			return err
		}
		return r.AddEvent(ctx, &domain.Event{TaskID: id, Kind: domain.EventUpdated, Actor: actor, CreatedAt: t.UpdatedAt, Payload: changed})
	})
	return out, err
}

// RunOptions tune how a run is queued.
type RunOptions struct {
	// NewSession starts a fresh agent session instead of resuming.
	NewSession bool `json:"new_session,omitempty"`
}

// QueueRun queues a run for a task with a harness: the first start, or a
// resume of the latest agent session of that harness. The task becomes queued.
func (s *Service) QueueRun(ctx context.Context, taskID int64, message string, opts RunOptions, actor string) (*domain.Run, error) {
	var run *domain.Run
	err := s.store.InTx(ctx, func(r *store.Repo) error {
		t, err := r.GetTask(ctx, taskID)
		if err != nil {
			return err
		}
		if t.Harness == "" {
			return domain.NewValidation("task has no harness; set harness before running it")
		}
		if strings.TrimSpace(t.RepoPath) == "" {
			return domain.NewValidation("task has no repo_path; the runner needs a repository")
		}
		if active, err := r.ActiveRun(ctx, taskID); err != nil {
			return err
		} else if active != nil {
			return domain.NewValidation("task already has an active run (%s)", active.State)
		}
		now := s.now()
		run = &domain.Run{TaskID: taskID, Harness: t.Harness, Message: strings.TrimSpace(message), CreatedAt: now}
		session := ""
		if !opts.NewSession {
			if session, err = latestSession(ctx, r, taskID, t.Harness); err != nil {
				return err
			}
		}
		if session != "" {
			run.Kind, run.ResumeSession = domain.RunResume, session
			if run.Message == "" {
				return domain.NewValidation("a reply message is required to resume the agent")
			}
			run.Prompt = ResumePrompt(run.Message)
		} else {
			run.Kind = domain.RunStart
			run.Prompt = StartPrompt(*t, run.Message)
		}
		if err := r.CreateRun(ctx, run); err != nil {
			return err
		}
		if err := t.SetStatus(domain.StatusQueued, now); err != nil {
			return err
		}
		t.UpdatedAt = now
		if err := r.UpdateTask(ctx, t); err != nil {
			return err
		}
		return r.AddEvent(ctx, &domain.Event{TaskID: taskID, Kind: EventRunQueued, Actor: actor, CreatedAt: now,
			Payload: map[string]any{"run_id": run.ID, "kind": string(run.Kind), "harness": string(run.Harness)}})
	})
	return run, err
}

func latestSession(ctx context.Context, r *store.Repo, taskID int64, h domain.Harness) (string, error) {
	ss, err := r.ListAgentSessions(ctx, taskID)
	if err != nil {
		return "", err
	}
	for _, s := range ss {
		if s.Harness == h {
			return s.SessionID, nil
		}
	}
	return "", nil
}

// StartPrompt builds the first prompt of an agent session.
func StartPrompt(t domain.Task, message string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Task %s: %s\n", t.Key, t.Title)
	if d := strings.TrimSpace(t.Description); d != "" {
		b.WriteString("\n" + d + "\n")
	}
	if t.Summary != "" {
		b.WriteString("\nPrevious result:\n" + t.Summary + "\n")
	}
	if message != "" {
		b.WriteString("\nMessage from the user:\n" + message + "\n")
	}
	b.WriteString("\n" + AgentContract)
	return b.String()
}

// ResumePrompt builds the prompt for continuing a session.
func ResumePrompt(message string) string {
	return "Message from the user:\n" + message + "\n\n" + AgentContract
}

// ClaimResult is what a runner gets for a claimed run.
type ClaimResult struct {
	Run  domain.Run  `json:"run"`
	Task domain.Task `json:"task"`
}

// RegisterRunner records runner info.
func (s *Service) RegisterRunner(ctx context.Context, info domain.RunnerInfo) error {
	info.LastSeen = s.now()
	if strings.TrimSpace(info.Name) == "" {
		return domain.NewValidation("runner name is required")
	}
	return s.store.Repo().UpsertRunner(ctx, info)
}

// Claim gives the runner the oldest matching queued run, or nil.
func (s *Service) Claim(ctx context.Context, runner string, harnesses []domain.Harness) (*ClaimResult, error) {
	var out *ClaimResult
	err := s.store.InTx(ctx, func(r *store.Repo) error {
		now := s.now()
		if err := r.TouchRunner(ctx, runner, now); err != nil {
			return err
		}
		run, err := r.ClaimNext(ctx, runner, harnesses, now.Add(LeaseDuration))
		if err != nil || run == nil {
			return err
		}
		t, err := r.GetTask(ctx, run.TaskID)
		if err != nil {
			return err
		}
		if err := t.SetStatus(domain.StatusInProgress, now); err != nil {
			return err
		}
		t.UpdatedAt = now
		if err := r.UpdateTask(ctx, t); err != nil {
			return err
		}
		if err := r.AddEvent(ctx, &domain.Event{TaskID: t.ID, Kind: EventRunClaimed, Actor: runner, CreatedAt: now,
			Payload: map[string]any{"run_id": run.ID, "runner": runner}}); err != nil {
			return err
		}
		out = &ClaimResult{Run: *run, Task: *t}
		return nil
	})
	return out, err
}

// Heartbeat extends the lease, marks the run running and reports a stop request.
func (s *Service) Heartbeat(ctx context.Context, runID int64, runner string) (stop bool, err error) {
	err = s.store.InTx(ctx, func(r *store.Repo) error {
		now := s.now()
		if err := r.MarkRunning(ctx, runID, runner, now); err != nil {
			return err
		}
		stop, err = r.ExtendLease(ctx, runID, runner, now.Add(LeaseDuration))
		return err
	})
	return stop, err
}

// AppendRunEvents stores a batch for a run owned by runner.
func (s *Service) AppendRunEvents(ctx context.Context, runID int64, runner string, events []domain.RunEvent) (int, error) {
	var n int
	err := s.store.InTx(ctx, func(r *store.Repo) error {
		run, err := r.GetRun(ctx, runID)
		if err != nil {
			return err
		}
		if run.RunnerName != runner || !run.State.Active() {
			return store.ErrRunNotFound
		}
		now := s.now()
		for i := range events {
			events[i].RunID = runID
			if events[i].Seq <= 0 {
				return domain.NewValidation("event seq must be positive")
			}
			if events[i].Kind == "" {
				return domain.NewValidation("event kind is required")
			}
			if events[i].CreatedAt.IsZero() {
				events[i].CreatedAt = now
			}
		}
		n, err = r.AppendRunEvents(ctx, events)
		return err
	})
	return n, err
}

// FinishInput is the final report of a run.
type FinishInput struct {
	State          domain.RunState `json:"state"`
	Reason         string          `json:"reason,omitempty"`
	Summary        string          `json:"summary,omitempty"`
	AgentSessionID string          `json:"agent_session_id,omitempty"`
	CostUSD        *float64        `json:"cost_usd,omitempty"`
}

// FinishRun closes a run and moves the task: done → done, everything else → waiting.
func (s *Service) FinishRun(ctx context.Context, runID int64, runner string, in FinishInput) error {
	if !in.State.Terminal() {
		return domain.NewValidation("finish state must be done, waiting, failed or stopped")
	}
	return s.store.InTx(ctx, func(r *store.Repo) error {
		run, err := r.GetRun(ctx, runID)
		if err != nil {
			return err
		}
		if run.RunnerName != runner {
			return store.ErrRunNotFound
		}
		return s.finishInTx(ctx, r, run, in, runner)
	})
}

func (s *Service) finishInTx(ctx context.Context, r *store.Repo, run *domain.Run, in FinishInput, actor string) error {
	now := s.now()
	run.State, run.Reason, run.Summary = in.State, in.Reason, strings.TrimSpace(in.Summary)
	run.AgentSessionID, run.CostUSD = in.AgentSessionID, in.CostUSD
	if run.AgentSessionID == "" {
		run.AgentSessionID = run.ResumeSession
	}
	if err := r.FinishRun(ctx, run, now); err != nil {
		return err
	}
	if run.AgentSessionID != "" && run.Kind != domain.RunHandoffNote {
		if err := r.UpsertAgentSession(ctx, domain.AgentSession{TaskID: run.TaskID, Harness: run.Harness,
			SessionID: run.AgentSessionID, CreatedAt: now, LastUsedAt: now}); err != nil {
			return err
		}
	}
	if run.Kind == domain.RunHandoffNote {
		if run.State == domain.RunStopped {
			return s.setWaiting(ctx, r, run.TaskID, now, "Harness switch cancelled.")
		}
		return s.afterHandoffNote(ctx, r, run, actor)
	}
	t, err := r.GetTask(ctx, run.TaskID)
	if err != nil {
		return err
	}
	status := domain.StatusWaiting
	if run.State == domain.RunDone {
		status = domain.StatusDone
	}
	if err := t.SetStatus(status, now); err != nil {
		return err
	}
	switch {
	case run.Summary != "":
		t.Summary = run.Summary
	case run.State == domain.RunFailed:
		t.Summary = "Run failed: " + run.Reason
	}
	t.UpdatedAt = now
	if err := r.UpdateTask(ctx, t); err != nil {
		return err
	}
	return r.AddEvent(ctx, &domain.Event{TaskID: t.ID, Kind: EventRunFinished, Actor: actor, CreatedAt: now,
		Payload: map[string]any{"run_id": run.ID, "state": string(run.State), "reason": run.Reason, "summary": run.Summary}})
}

// ReapExpired fails runs whose runner stopped sending heartbeats (AC-B9).
func (s *Service) ReapExpired(ctx context.Context) (int, error) {
	expired, err := s.store.Repo().ExpiredRuns(ctx, s.now())
	if err != nil {
		return 0, err
	}
	n := 0
	for i := range expired {
		run := expired[i]
		err := s.store.InTx(ctx, func(r *store.Repo) error {
			return s.finishInTx(ctx, r, &run, FinishInput{State: domain.RunFailed, Reason: domain.ReasonRunnerLost}, "board")
		})
		if err == nil {
			n++
		}
	}
	return n, nil
}

// StopRun requests a stop of the task's active run.
func (s *Service) StopRun(ctx context.Context, taskID int64, actor string) error {
	return s.store.InTx(ctx, func(r *store.Repo) error {
		run, err := r.ActiveRun(ctx, taskID)
		if err != nil {
			return err
		}
		if run == nil {
			return domain.NewValidation("task has no active run")
		}
		now := s.now()
		if err := r.RequestStop(ctx, run.ID, now); err != nil {
			return err
		}
		if run.State == domain.RunQueued {
			t, err := r.GetTask(ctx, taskID)
			if err != nil {
				return err
			}
			if err := t.SetStatus(domain.StatusWaiting, now); err != nil {
				return err
			}
			t.UpdatedAt = now
			if err := r.UpdateTask(ctx, t); err != nil {
				return err
			}
		}
		return r.AddEvent(ctx, &domain.Event{TaskID: taskID, Kind: domain.EventNote, Actor: actor, CreatedAt: now,
			Payload: map[string]any{"text": fmt.Sprintf("stop requested for run %d", run.ID)}})
	})
}

// Runs returns the runs of a task.
func (s *Service) Runs(ctx context.Context, taskID int64) ([]domain.Run, error) {
	if _, err := s.store.Repo().GetTask(ctx, taskID); err != nil {
		return nil, err
	}
	return s.store.Repo().ListRuns(ctx, taskID)
}

// RunEvents returns events of a run after seq.
func (s *Service) RunEvents(ctx context.Context, runID, after int64, limit int) ([]domain.RunEvent, error) {
	if _, err := s.store.Repo().GetRun(ctx, runID); err != nil {
		return nil, err
	}
	return s.store.Repo().ListRunEvents(ctx, runID, after, limit)
}

// RunBadge is the run state shown on a board card.
type RunBadge struct {
	RunID     int64           `json:"run_id"`
	State     domain.RunState `json:"state"`
	Harness   domain.Harness  `json:"harness"`
	Runner    string          `json:"runner,omitempty"`
	StartedAt *time.Time      `json:"started_at,omitempty"`
}

// ActiveRunBadges maps task id to its active run.
func (s *Service) ActiveRunBadges(ctx context.Context) (map[int64]RunBadge, error) {
	runs, err := s.store.Repo().ActiveRuns(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]RunBadge, len(runs))
	for _, r := range runs {
		out[r.TaskID] = RunBadge{RunID: r.ID, State: r.State, Harness: r.Harness, Runner: r.RunnerName, StartedAt: r.StartedAt}
	}
	return out, nil
}

// Runners lists registered runners.
func (s *Service) Runners(ctx context.Context) ([]domain.RunnerInfo, error) {
	return s.store.Repo().ListRunners(ctx)
}

// Runner task event kinds (spec §6.3.1).
const (
	EventWorktreeRemoved domain.EventKind = "worktree_removed"
	EventWorktreeStale   domain.EventKind = "worktree_stale"
)

// RunnerTaskEvent lets a runner report worktree cleanup on a task it has run.
func (s *Service) RunnerTaskEvent(ctx context.Context, taskID int64, runner string, kind domain.EventKind, payload map[string]any) error {
	if kind != EventWorktreeRemoved && kind != EventWorktreeStale {
		return domain.NewValidation("runner may only report worktree_removed or worktree_stale")
	}
	return s.store.InTx(ctx, func(r *store.Repo) error {
		runs, err := r.ListRuns(ctx, taskID)
		if err != nil {
			return err
		}
		owned := false
		for _, run := range runs {
			if run.RunnerName == runner {
				owned = true
				break
			}
		}
		if !owned {
			return domain.ErrForbidden
		}
		return r.AddEvent(ctx, &domain.Event{TaskID: taskID, Kind: kind, Actor: runner, CreatedAt: s.now(), Payload: payload})
	})
}

func (s *Service) setWaiting(ctx context.Context, r *store.Repo, taskID int64, now time.Time, summary string) error {
	t, err := r.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if err := t.SetStatus(domain.StatusWaiting, now); err != nil {
		return err
	}
	if summary != "" {
		t.Summary = summary
	}
	t.UpdatedAt = now
	return r.UpdateTask(ctx, t)
}
