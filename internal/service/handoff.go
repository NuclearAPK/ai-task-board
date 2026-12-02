package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
	"github.com/NuclearAPK/ai-task-board/internal/store"
)

// HandoffLimit caps the handoff prompt (spec §6.7).
const HandoffLimit = 60000

// GitStateMarker is replaced by the runner with the worktree's git state.
const GitStateMarker = domain.GitStateMarker

// HandoffNoteRequest is sent to the current session in a graceful switch.
const HandoffNoteRequest = "Write a handoff note for another agent who will continue this task in a different tool: " +
	"current state, decisions made, what is left and any traps. Do not change files. Start the note with HANDOFF:"

// EventHarnessSwitched marks a switch in task history.
const EventHarnessSwitched domain.EventKind = "harness_switched"

// SwitchOptions tune a harness switch.
type SwitchOptions struct {
	// Graceful asks the current session for a HANDOFF: note first.
	Graceful bool `json:"graceful,omitempty"`
	// ResumePrevious resumes the target harness's earlier session with a delta
	// instead of starting a new session with a full handoff.
	ResumePrevious bool `json:"resume_previous,omitempty"`
}

// SwitchHarness continues a task in another harness (AC-B16…B19).
func (s *Service) SwitchHarness(ctx context.Context, taskID int64, target domain.Harness, message string, opts SwitchOptions, actor string) (*domain.Run, error) {
	if !target.Valid() {
		return nil, domain.NewValidation("unknown harness %q", target)
	}
	message = strings.TrimSpace(message)
	var out *domain.Run
	err := s.store.InTx(ctx, func(r *store.Repo) error {
		t, err := r.GetTask(ctx, taskID)
		if err != nil {
			return err
		}
		if t.Harness == target {
			return domain.NewValidation("task already uses %s; send a normal reply instead", target)
		}
		if strings.TrimSpace(t.RepoPath) == "" {
			return domain.NewValidation("task has no repo_path")
		}
		if active, err := r.ActiveRun(ctx, taskID); err != nil {
			return err
		} else if active != nil {
			return domain.NewValidation("task already has an active run (%s)", active.State)
		}
		now := s.now()
		from := t.Harness

		if opts.Graceful && from != "" {
			current, err := latestSession(ctx, r, taskID, from)
			if err != nil {
				return err
			}
			if current != "" {
				note := &domain.Run{TaskID: taskID, Kind: domain.RunHandoffNote, Harness: from, ResumeSession: current,
					Message: HandoffNoteRequest, Prompt: HandoffNoteRequest, CreatedAt: now,
					SwitchTo: target, SwitchMessage: message}
				if err := r.CreateRun(ctx, note); err != nil {
					return err
				}
				out = note
				return s.markQueued(ctx, r, t, now, actor, note)
			}
			// No session to ask: fall through to a plain switch.
		}

		run, mode, err := s.buildSwitchRun(ctx, r, t, target, message, "", opts.ResumePrevious, now)
		if err != nil {
			return err
		}
		if err := r.CreateRun(ctx, run); err != nil {
			return err
		}
		out = run
		t.Harness = target
		if err := s.markQueued(ctx, r, t, now, actor, run); err != nil {
			return err
		}
		return r.AddEvent(ctx, &domain.Event{TaskID: taskID, Kind: EventHarnessSwitched, Actor: actor, CreatedAt: now,
			Payload: map[string]any{"from": string(from), "to": string(target), "mode": mode, "handoff_chars": len(run.Prompt), "note": false}})
	})
	return out, err
}

func (s *Service) markQueued(ctx context.Context, r *store.Repo, t *domain.Task, now time.Time, actor string, run *domain.Run) error {
	if err := t.SetStatus(domain.StatusQueued, now); err != nil {
		return err
	}
	t.UpdatedAt = now
	if err := r.UpdateTask(ctx, t); err != nil {
		return err
	}
	return r.AddEvent(ctx, &domain.Event{TaskID: t.ID, Kind: EventRunQueued, Actor: actor, CreatedAt: now,
		Payload: map[string]any{"run_id": run.ID, "kind": string(run.Kind), "harness": string(run.Harness)}})
}

// buildSwitchRun prepares the run in the target harness: resume of an earlier
// session with a delta, or a new session with a full handoff.
func (s *Service) buildSwitchRun(ctx context.Context, r *store.Repo, t *domain.Task, target domain.Harness, message, note string, resumePrevious bool, now time.Time) (*domain.Run, string, error) {
	runs, err := r.ListRuns(ctx, t.ID)
	if err != nil {
		return nil, "", err
	}
	if resumePrevious {
		sessions, err := r.ListAgentSessions(ctx, t.ID)
		if err != nil {
			return nil, "", err
		}
		for _, sess := range sessions {
			if sess.Harness == target {
				prompt := DeltaPrompt(runs, sess.LastUsedAt, message)
				return &domain.Run{TaskID: t.ID, Kind: domain.RunResume, Harness: target, ResumeSession: sess.SessionID,
					Message: message, Prompt: prompt, CreatedAt: now}, "resume_previous", nil
			}
		}
	}
	events := map[int64][]domain.RunEvent{}
	for _, run := range runs {
		ev, err := r.ListRunEvents(ctx, run.ID, 0, 0)
		if err != nil {
			return nil, "", err
		}
		events[run.ID] = ev
	}
	prompt := BuildHandoff(*t, runs, events, note, message, HandoffLimit)
	return &domain.Run{TaskID: t.ID, Kind: domain.RunSwitch, Harness: target, Message: message, Prompt: prompt, CreatedAt: now}, "new", nil
}

// afterHandoffNote queues the planned switch once the note run ended.
func (s *Service) afterHandoffNote(ctx context.Context, r *store.Repo, note *domain.Run, actor string) error {
	t, err := r.GetTask(ctx, note.TaskID)
	if err != nil {
		return err
	}
	now := s.now()
	text := ""
	if note.State == domain.RunDone {
		text = note.Summary
	}
	run, _, err := s.buildSwitchRun(ctx, r, t, note.SwitchTo, note.SwitchMessage, text, false, now)
	if err != nil {
		return err
	}
	if err := r.CreateRun(ctx, run); err != nil {
		return err
	}
	from := t.Harness
	t.Harness = note.SwitchTo
	if err := s.markQueued(ctx, r, t, now, actor, run); err != nil {
		return err
	}
	return r.AddEvent(ctx, &domain.Event{TaskID: t.ID, Kind: EventHarnessSwitched, Actor: actor, CreatedAt: now,
		Payload: map[string]any{"from": string(from), "to": string(note.SwitchTo), "mode": "new", "handoff_chars": len(run.Prompt), "note": text != ""}})
}

// BuildHandoff renders the handoff for a new session in another harness.
// When too long, the oldest conversation items are dropped first; task,
// summaries, git state, note and the user message are always kept.
func BuildHandoff(t domain.Task, runs []domain.Run, events map[int64][]domain.RunEvent, note, message string, limit int) string {
	var head strings.Builder
	fmt.Fprintf(&head, "You are continuing task %s in a new session. Another agent worked on it before; this is the handoff.\n\n", t.Key)
	fmt.Fprintf(&head, "## Task\n%s\n", t.Title)
	if d := strings.TrimSpace(t.Description); d != "" {
		head.WriteString("\n" + d + "\n")
	}
	var summaries []string
	for i := len(runs) - 1; i >= 0; i-- {
		if s := strings.TrimSpace(runs[i].Summary); s != "" && runs[i].Kind != domain.RunHandoffNote {
			summaries = append(summaries, fmt.Sprintf("- [%s, %s] %s", runs[i].Harness, runs[i].State, s))
		}
	}
	if len(summaries) > 0 {
		head.WriteString("\n## Results so far (newest first)\n" + strings.Join(summaries, "\n") + "\n")
	}
	if strings.TrimSpace(note) != "" {
		head.WriteString("\n## Handoff note from the previous agent\n" + strings.TrimSpace(note) + "\n")
	}

	var tail strings.Builder
	tail.WriteString("\n## Git state of the worktree\n" + GitStateMarker + "\n")
	if message != "" {
		tail.WriteString("\n## Message from the user\n" + message + "\n")
	}
	tail.WriteString("\n" + AgentContract)

	items := conversation(runs, events)
	budget := limit - head.Len() - tail.Len() - len("\n## Conversation\n") - 64
	kept := len(items)
	size := 0
	for i := len(items) - 1; i >= 0; i-- {
		if size+len(items[i])+1 > budget {
			kept = len(items) - 1 - i
			break
		}
		size += len(items[i]) + 1
	}
	var b strings.Builder
	b.WriteString(head.String())
	if len(items) > 0 {
		b.WriteString("\n## Conversation\n")
		if omitted := len(items) - kept; omitted > 0 {
			fmt.Fprintf(&b, "(%d earlier items omitted)\n", omitted)
		}
		for _, it := range items[len(items)-kept:] {
			b.WriteString(it + "\n")
		}
	}
	b.WriteString(tail.String())
	return b.String()
}

// conversation renders runs as one line or block per item.
func conversation(runs []domain.Run, events map[int64][]domain.RunEvent) []string {
	var items []string
	for _, run := range runs {
		if run.Kind == domain.RunHandoffNote {
			continue
		}
		if m := strings.TrimSpace(run.Message); m != "" {
			items = append(items, "User: "+m)
		}
		calls := map[string]int{} // tool call id -> item index
		for _, ev := range events[run.ID] {
			switch ev.Kind {
			case domain.RunEventAgentText:
				if s, _ := ev.Payload["text"].(string); strings.TrimSpace(s) != "" {
					items = append(items, fmt.Sprintf("Agent (%s): %s", run.Harness, strings.TrimSpace(s)))
				}
			case domain.RunEventToolCall:
				tool, _ := ev.Payload["tool"].(string)
				input, _ := ev.Payload["input"].(string)
				items = append(items, fmt.Sprintf("  · %s: %s → ?", tool, oneLine(input, 120)))
				if id, _ := ev.Payload["id"].(string); id != "" {
					calls[id] = len(items) - 1
				}
			case domain.RunEventToolResult:
				id, _ := ev.Payload["id"].(string)
				if i, ok := calls[id]; ok {
					status := "ok"
					if isErr, _ := ev.Payload["is_error"].(bool); isErr {
						status = "error"
					}
					items[i] = strings.TrimSuffix(items[i], "?") + status
				}
			case domain.RunEventFileChange:
				if p, _ := ev.Payload["path"].(string); p != "" {
					items = append(items, "  · changed "+p)
				}
			}
		}
	}
	return items
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// DeltaPrompt is sent when resuming an earlier session of the target harness:
// results and user messages since that session was last used.
func DeltaPrompt(runs []domain.Run, since time.Time, message string) string {
	var b strings.Builder
	b.WriteString("You are back on this task. Meanwhile other agents continued it.\n")
	var lines []string
	for _, run := range runs {
		if run.CreatedAt.Before(since) || run.Kind == domain.RunHandoffNote {
			continue
		}
		if m := strings.TrimSpace(run.Message); m != "" {
			lines = append(lines, "User: "+m)
		}
		if s := strings.TrimSpace(run.Summary); s != "" {
			lines = append(lines, fmt.Sprintf("Result [%s, %s]: %s", run.Harness, run.State, s))
		}
	}
	if len(lines) > 0 {
		b.WriteString("\n## Since your last turn\n" + strings.Join(lines, "\n") + "\n")
	}
	b.WriteString("\n## Git state of the worktree\n" + GitStateMarker + "\n")
	if message != "" {
		b.WriteString("\n## Message from the user\n" + message + "\n")
	}
	b.WriteString("\n" + AgentContract)
	return b.String()
}
