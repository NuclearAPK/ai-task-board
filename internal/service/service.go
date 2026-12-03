// Package service implements ai-task-board use cases on top of the store.
package service

import (
	"context"
	"strings"
	"time"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
	"github.com/NuclearAPK/ai-task-board/internal/store"
)

// JiraClient posts comments to Jira issues.
type JiraClient interface {
	AddComment(ctx context.Context, issueKey, body string) error
}

// CommentBuilder renders a Jira comment from a report.
type CommentBuilder func(summary string, t domain.Task, sessions []domain.SessionLink) string

// Service is the application layer.
type Service struct {
	store   *store.Store
	jira    JiraClient // nil when Jira is not configured
	comment CommentBuilder
	now     func() time.Time
}

// Option configures a Service.
type Option func(*Service)

// WithJira enables Jira reports.
func WithJira(c JiraClient, b CommentBuilder) Option {
	return func(s *Service) { s.jira, s.comment = c, b }
}

// WithClock overrides the clock (tests).
func WithClock(now func() time.Time) Option { return func(s *Service) { s.now = now } }

// New creates a Service.
func New(st *store.Store, opts ...Option) *Service {
	s := &Service{store: st, now: func() time.Time { return time.Now().UTC() }}
	for _, o := range opts {
		o(s)
	}
	return s
}

// JiraEnabled reports whether Jira reports can be sent.
func (s *Service) JiraEnabled() bool { return s.jira != nil }

// SessionInput identifies an agent session.
type SessionInput struct {
	Harness   string `json:"harness"`
	SessionID string `json:"session_id"`
	Title     string `json:"title,omitempty"`
	URL       string `json:"url,omitempty"`
}

// CreateInput is the payload for Create.
type CreateInput struct {
	Title       string        `json:"title"`
	Description string        `json:"description,omitempty"`
	Status      domain.Status `json:"status,omitempty"`
	Project     string        `json:"project,omitempty"`
	RepoPath    string        `json:"repo_path,omitempty"`
	Branch      string        `json:"branch,omitempty"`
	JiraKey     string        `json:"jira_key,omitempty"`
	Session     *SessionInput `json:"session,omitempty"`
}

// UpdateInput changes only non-nil fields.
type UpdateInput struct {
	Title       *string `json:"title,omitempty"`
	Description *string `json:"description,omitempty"`
	Project     *string `json:"project,omitempty"`
	RepoPath    *string `json:"repo_path,omitempty"`
	Branch      *string `json:"branch,omitempty"`
	JiraKey     *string `json:"jira_key,omitempty"`
}

// TaskDetail is a task with its sessions and recent history.
type TaskDetail struct {
	domain.Task
	Sessions []domain.SessionLink `json:"sessions"`
	Events   []domain.Event       `json:"events"`
}

// Create adds a task, optionally linking a session in the same transaction (AC-1).
func (s *Service) Create(ctx context.Context, in CreateInput, actor string) (*domain.Task, error) {
	now := s.now()
	t := &domain.Task{
		Title:       strings.TrimSpace(in.Title),
		Description: in.Description,
		Status:      in.Status,
		Project:     strings.TrimSpace(in.Project),
		RepoPath:    strings.TrimSpace(in.RepoPath),
		Branch:      strings.TrimSpace(in.Branch),
		JiraKey:     strings.TrimSpace(in.JiraKey),
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if t.Status == "" {
		t.Status = domain.StatusBacklog
	}
	if err := t.Validate(); err != nil {
		return nil, err
	}
	var link *domain.SessionLink
	if in.Session != nil {
		l := toLink(*in.Session, now)
		if err := l.Validate(); err != nil {
			return nil, err
		}
		link = &l
	}
	if err := t.SetStatus(t.Status, now); err != nil {
		return nil, err
	}
	err := s.store.InTx(ctx, func(r *store.Repo) error {
		maxPos, err := r.MaxPosition(ctx, t.Status)
		if err != nil {
			return err
		}
		t.Position = maxPos + 1
		if err := r.InsertTask(ctx, t); err != nil {
			return err
		}
		if err := r.AddEvent(ctx, &domain.Event{TaskID: t.ID, Kind: domain.EventCreated, Actor: actor, CreatedAt: now,
			Payload: map[string]any{"title": t.Title, "status": string(t.Status)}}); err != nil {
			return err
		}
		if link != nil {
			link.TaskID = t.ID
			return s.linkInTx(ctx, r, *link, actor)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return t, nil
}

// Get returns a task with sessions and the last eventsLimit events (<=0: all).
func (s *Service) Get(ctx context.Context, id int64, eventsLimit int) (*TaskDetail, error) {
	r := s.store.Repo()
	t, err := r.GetTask(ctx, id)
	if err != nil {
		return nil, err
	}
	ls, err := r.ListSessions(ctx, id)
	if err != nil {
		return nil, err
	}
	ev, err := r.ListEvents(ctx, id, eventsLimit)
	if err != nil {
		return nil, err
	}
	return &TaskDetail{Task: *t, Sessions: ls, Events: ev}, nil
}

// List returns tasks matching f.
func (s *Service) List(ctx context.Context, f store.ListFilter) ([]domain.Task, error) {
	if f.Status != "" && !f.Status.Valid() {
		return nil, domain.NewValidation("unknown status %q", f.Status)
	}
	return s.store.Repo().ListTasks(ctx, f)
}

// SessionCounts returns the number of linked sessions per task.
func (s *Service) SessionCounts(ctx context.Context) (map[int64]int, error) {
	return s.store.Repo().CountSessions(ctx)
}

// Update changes task fields.
func (s *Service) Update(ctx context.Context, id int64, in UpdateInput, actor string) (*domain.Task, error) {
	var out *domain.Task
	err := s.store.InTx(ctx, func(r *store.Repo) error {
		t, err := r.GetTask(ctx, id)
		if err != nil {
			return err
		}
		changed := map[string]any{}
		set := func(name string, dst *string, v *string, trim bool) {
			if v == nil {
				return
			}
			nv := *v
			if trim {
				nv = strings.TrimSpace(nv)
			}
			if nv != *dst {
				*dst = nv
				changed[name] = nv
			}
		}
		set("title", &t.Title, in.Title, true)
		set("description", &t.Description, in.Description, false)
		set("project", &t.Project, in.Project, true)
		set("repo_path", &t.RepoPath, in.RepoPath, true)
		set("branch", &t.Branch, in.Branch, true)
		set("jira_key", &t.JiraKey, in.JiraKey, true)
		if err := t.Validate(); err != nil {
			return err
		}
		out = t
		if len(changed) == 0 {
			return nil
		}
		if _, ok := changed["description"]; ok {
			changed["description"] = "(changed)"
		}
		t.UpdatedAt = s.now()
		if err := r.UpdateTask(ctx, t); err != nil {
			return err
		}
		return r.AddEvent(ctx, &domain.Event{TaskID: id, Kind: domain.EventUpdated, Actor: actor, CreatedAt: t.UpdatedAt, Payload: changed})
	})
	return out, err
}

// Move changes status and, optionally, position (AC-4, AC-5).
// Without position the task goes to the end of the target column.
// A non-empty summary replaces the task summary (spec 0002 §7).
func (s *Service) Move(ctx context.Context, id int64, status domain.Status, position *float64, summary, actor string) (*domain.Task, error) {
	if !status.Valid() {
		return nil, domain.NewValidation("unknown status %q", status)
	}
	var out *domain.Task
	err := s.store.InTx(ctx, func(r *store.Repo) error {
		t, err := r.GetTask(ctx, id)
		if err != nil {
			return err
		}
		from := t.Status
		now := s.now()
		switch {
		case position != nil:
			t.Position = *position
		case from != status:
			maxPos, err := r.MaxPosition(ctx, status)
			if err != nil {
				return err
			}
			t.Position = maxPos + 1
		}
		if err := t.SetStatus(status, now); err != nil {
			return err
		}
		summary = strings.TrimSpace(summary)
		if summary != "" {
			t.Summary = summary
		}
		t.UpdatedAt = now
		if err := r.UpdateTask(ctx, t); err != nil {
			return err
		}
		out = t
		if from == status && summary == "" {
			return nil // reorder inside a column is not history-worthy
		}
		payload := map[string]any{"from": string(from), "to": string(status)}
		if summary != "" {
			payload["summary"] = summary
		}
		return r.AddEvent(ctx, &domain.Event{TaskID: id, Kind: domain.EventMoved, Actor: actor, CreatedAt: now, Payload: payload})
	})
	return out, err
}

// Note appends a free-text note to history.
func (s *Service) Note(ctx context.Context, id int64, text, actor string) (*domain.Event, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, domain.NewValidation("note text is required")
	}
	var e *domain.Event
	err := s.store.InTx(ctx, func(r *store.Repo) error {
		if _, err := r.GetTask(ctx, id); err != nil {
			return err
		}
		e = &domain.Event{TaskID: id, Kind: domain.EventNote, Actor: actor, CreatedAt: s.now(), Payload: map[string]any{"text": text}}
		return r.AddEvent(ctx, e)
	})
	return e, err
}

// LinkSession links a session to a task (AC-2). It reports whether a new link was created.
func (s *Service) LinkSession(ctx context.Context, id int64, in SessionInput, actor string) (bool, error) {
	l := toLink(in, s.now())
	l.TaskID = id
	if err := l.Validate(); err != nil {
		return false, err
	}
	var created bool
	err := s.store.InTx(ctx, func(r *store.Repo) error {
		if _, err := r.GetTask(ctx, id); err != nil {
			return err
		}
		ok, err := r.LinkSession(ctx, l)
		if err != nil || !ok {
			return err
		}
		created = true
		return r.AddEvent(ctx, &domain.Event{TaskID: id, Kind: domain.EventSessionLinked, Actor: actor, CreatedAt: l.LinkedAt,
			Payload: map[string]any{"harness": l.Harness, "session_id": l.SessionID, "title": l.Title}})
	})
	return created, err
}

func (s *Service) linkInTx(ctx context.Context, r *store.Repo, l domain.SessionLink, actor string) error {
	ok, err := r.LinkSession(ctx, l)
	if err != nil || !ok {
		return err
	}
	return r.AddEvent(ctx, &domain.Event{TaskID: l.TaskID, Kind: domain.EventSessionLinked, Actor: actor, CreatedAt: l.LinkedAt,
		Payload: map[string]any{"harness": l.Harness, "session_id": l.SessionID, "title": l.Title}})
}

// FindBySession returns tasks linked to a session id (AC-3).
func (s *Service) FindBySession(ctx context.Context, sessionID string) ([]domain.Task, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, domain.NewValidation("session_id is required")
	}
	r := s.store.Repo()
	ids, err := r.FindTaskIDsBySession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Task, 0, len(ids))
	for _, id := range ids {
		t, err := r.GetTask(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, nil
}

// JiraReport posts a "what was done" comment to the task's Jira issue (AC-6..AC-9).
func (s *Service) JiraReport(ctx context.Context, id int64, summary, actor string) error {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return domain.NewValidation("summary is required")
	}
	if s.jira == nil {
		return domain.ErrJiraNotConfigured
	}
	d, err := s.Get(ctx, id, 0)
	if err != nil {
		return err
	}
	if d.JiraKey == "" {
		return domain.ErrJiraKeyMissing
	}
	body := s.comment(summary, d.Task, d.Sessions)
	sendErr := s.jira.AddComment(ctx, d.JiraKey, body)

	e := &domain.Event{TaskID: id, Actor: actor, CreatedAt: s.now(), Payload: map[string]any{"jira_key": d.JiraKey, "summary": summary}}
	if sendErr != nil {
		e.Kind = domain.EventJiraCommentFailed
		e.Payload["error"] = sendErr.Error()
	} else {
		e.Kind = domain.EventJiraCommentSent
	}
	if err := s.store.Repo().AddEvent(ctx, e); err != nil {
		return err
	}
	if sendErr != nil {
		return &domain.Error{Code: domain.CodeJiraRequestFailed, Message: sendErr.Error()}
	}
	return nil
}

func toLink(in SessionInput, now time.Time) domain.SessionLink {
	return domain.SessionLink{
		Harness:   strings.TrimSpace(in.Harness),
		SessionID: strings.TrimSpace(in.SessionID),
		Title:     strings.TrimSpace(in.Title),
		URL:       strings.TrimSpace(in.URL),
		LinkedAt:  now,
	}
}
