// Package mcpserver exposes ai-task-board use cases as MCP tools.
package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
	"github.com/NuclearAPK/ai-task-board/internal/service"
	"github.com/NuclearAPK/ai-task-board/internal/store"
)

// Instructions are sent to MCP clients on initialize.
const Instructions = `ai-task-board is the user's personal kanban board for AI coding sessions.
Workflow for every session that works on a task:
1. At session start call task_find_by_session with your session id. If nothing is found,
   find the task with task_list (by text or project) or create it with task_create, then
   call task_link_session. Pass your harness name (for example "claude-code" or "codex").
2. Record progress, decisions and blockers with task_note.
3. Move the task with task_move when its state changes: in_progress while working,
   waiting when blocked on the user or someone else, done when finished. Moving to
   done or waiting requires a summary.
4. Keep branch and project up to date with task_update.
Jira: set jira_key only when the user explicitly named the Jira issue in this session.
Never guess or infer a Jira key. Call task_jira_report only when the user asks to report.`

// New builds the MCP server.
func New(svc *service.Service, version string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "ai-task-board", Version: version}, &mcp.ServerOptions{Instructions: Instructions})
	t := &tools{svc: svc}

	mcp.AddTool(s, &mcp.Tool{Name: "task_create", Description: "Create a task on the board. Pass session to link the current session at once. Status defaults to backlog. Set jira_key only if the user explicitly named the Jira issue."}, t.create)
	mcp.AddTool(s, &mcp.Tool{Name: "task_get", Description: "Get a task with linked sessions and recent history."}, t.get)
	mcp.AddTool(s, &mcp.Tool{Name: "task_list", Description: "List tasks. Filter by status (backlog, in_progress, waiting, done), project, jira_key or text."}, t.list)
	mcp.AddTool(s, &mcp.Tool{Name: "task_update", Description: "Change task title, description, project, repo_path, branch or jira_key. Omitted fields stay unchanged; empty string clears a field. Set jira_key only if the user explicitly named the Jira issue."}, t.update)
	mcp.AddTool(s, &mcp.Tool{Name: "task_move", Description: "Move a task to another status column: backlog, in_progress, waiting, done. Moving to done or waiting requires a summary: what was done, or what you are waiting for."}, t.move)
	mcp.AddTool(s, &mcp.Tool{Name: "task_note", Description: "Add a note to task history: progress, decision, blocker, what is left."}, t.note)
	mcp.AddTool(s, &mcp.Tool{Name: "task_link_session", Description: "Link an agent session to a task. Call it when a session starts working on an existing task."}, t.link)
	mcp.AddTool(s, &mcp.Tool{Name: "task_find_by_session", Description: "Find tasks linked to a session id. Call it at session start to continue the right task."}, t.findBySession)
	mcp.AddTool(s, &mcp.Tool{Name: "task_jira_report", Description: "Post a 'what was done' comment to the task's Jira issue. Only when the user asks. Requires Jira configured on the server and jira_key on the task."}, t.jiraReport)
	return s
}

// Handler returns the streamable HTTP handler for /mcp.
func Handler(s *mcp.Server) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil)
}

type tools struct {
	svc *service.Service
}

// Session identifies the calling agent session.
type Session struct {
	Harness   string `json:"harness" jsonschema:"agent host name, for example claude-code or codex"`
	SessionID string `json:"session_id" jsonschema:"session id in that harness"`
	Title     string `json:"title,omitempty" jsonschema:"optional session title"`
	URL       string `json:"url,omitempty" jsonschema:"optional link to the session"`
}

func (s Session) input() service.SessionInput {
	return service.SessionInput{Harness: s.Harness, SessionID: s.SessionID, Title: s.Title, URL: s.URL}
}

// CreateArgs are task_create arguments.
type CreateArgs struct {
	Title       string   `json:"title" jsonschema:"short task title, 1..200 characters"`
	Description string   `json:"description,omitempty" jsonschema:"markdown description"`
	Status      string   `json:"status,omitempty" jsonschema:"backlog (default), in_progress, waiting or done"`
	Project     string   `json:"project,omitempty" jsonschema:"project or repository name"`
	RepoPath    string   `json:"repo_path,omitempty" jsonschema:"local repository path"`
	Branch      string   `json:"branch,omitempty" jsonschema:"git branch"`
	JiraKey     string   `json:"jira_key,omitempty" jsonschema:"Jira issue key like ABC-123; only if the user named it"`
	Session     *Session `json:"session,omitempty" jsonschema:"current session to link"`
	Actor       string   `json:"actor,omitempty" jsonschema:"who makes the change; defaults to session harness"`
}

// TaskKeyArgs select a task.
type TaskKeyArgs struct {
	Task string `json:"task" jsonschema:"task key like TB-7 or numeric id"`
}

// GetArgs are task_get arguments.
type GetArgs struct {
	Task   string `json:"task" jsonschema:"task key like TB-7 or numeric id"`
	Events int    `json:"events,omitempty" jsonschema:"number of recent history events, default 20, -1 for all"`
}

// ListArgs are task_list arguments.
type ListArgs struct {
	Status  string `json:"status,omitempty" jsonschema:"backlog, in_progress, waiting or done"`
	Project string `json:"project,omitempty"`
	JiraKey string `json:"jira_key,omitempty"`
	Text    string `json:"text,omitempty" jsonschema:"substring of title or description"`
	Limit   int    `json:"limit,omitempty" jsonschema:"max tasks, default 50"`
}

// UpdateArgs are task_update arguments.
type UpdateArgs struct {
	Task        string  `json:"task" jsonschema:"task key like TB-7"`
	Title       *string `json:"title,omitempty"`
	Description *string `json:"description,omitempty"`
	Project     *string `json:"project,omitempty"`
	RepoPath    *string `json:"repo_path,omitempty"`
	Branch      *string `json:"branch,omitempty"`
	JiraKey     *string `json:"jira_key,omitempty" jsonschema:"only if the user named it"`
	Actor       string  `json:"actor,omitempty"`
}

// MoveArgs are task_move arguments.
type MoveArgs struct {
	Task    string `json:"task" jsonschema:"task key like TB-7"`
	Status  string `json:"status" jsonschema:"backlog, in_progress, waiting or done"`
	Summary string `json:"summary,omitempty" jsonschema:"required for done and waiting: what was done, or what you are waiting for"`
	Actor   string `json:"actor,omitempty"`
}

// NoteArgs are task_note arguments.
type NoteArgs struct {
	Task  string `json:"task" jsonschema:"task key like TB-7"`
	Text  string `json:"text" jsonschema:"note text, markdown"`
	Actor string `json:"actor,omitempty"`
}

// LinkArgs are task_link_session arguments.
type LinkArgs struct {
	Task    string  `json:"task" jsonschema:"task key like TB-7"`
	Session Session `json:"session"`
}

// FindArgs are task_find_by_session arguments.
type FindArgs struct {
	SessionID string `json:"session_id"`
}

// JiraArgs are task_jira_report arguments.
type JiraArgs struct {
	Task    string `json:"task" jsonschema:"task key like TB-7"`
	Summary string `json:"summary" jsonschema:"what was implemented, for the Jira comment"`
	Actor   string `json:"actor,omitempty"`
}

// TaskOut wraps one task.
type TaskOut struct {
	Task domain.Task `json:"task"`
}

// TasksOut wraps a task list.
type TasksOut struct {
	Tasks []domain.Task `json:"tasks"`
}

// DetailOut wraps a task with sessions and events.
type DetailOut struct {
	Task     domain.Task          `json:"task"`
	Sessions []domain.SessionLink `json:"sessions"`
	Events   []domain.Event       `json:"events"`
}

// OKOut is a generic result.
type OKOut struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

func toolErr(err error) error {
	return fmt.Errorf("%s: %w", domain.CodeOf(err), err)
}

func actorOr(a, def string) string {
	if a != "" {
		return a
	}
	if def != "" {
		return def
	}
	return "mcp"
}

func parse(key string) (int64, error) {
	id, err := domain.ParseTaskKey(key)
	if err != nil {
		return 0, toolErr(err)
	}
	return id, nil
}

func (t *tools) create(ctx context.Context, _ *mcp.CallToolRequest, a CreateArgs) (*mcp.CallToolResult, TaskOut, error) {
	in := service.CreateInput{Title: a.Title, Description: a.Description, Status: domain.Status(a.Status),
		Project: a.Project, RepoPath: a.RepoPath, Branch: a.Branch, JiraKey: a.JiraKey}
	harness := ""
	if a.Session != nil {
		si := a.Session.input()
		in.Session = &si
		harness = a.Session.Harness
	}
	task, err := t.svc.Create(ctx, in, actorOr(a.Actor, harness))
	if err != nil {
		return nil, TaskOut{}, toolErr(err)
	}
	return nil, TaskOut{Task: *task}, nil
}

func (t *tools) get(ctx context.Context, _ *mcp.CallToolRequest, a GetArgs) (*mcp.CallToolResult, DetailOut, error) {
	id, err := parse(a.Task)
	if err != nil {
		return nil, DetailOut{}, err
	}
	limit := a.Events
	switch {
	case limit == 0:
		limit = 20
	case limit < 0:
		limit = 0
	}
	d, err := t.svc.Get(ctx, id, limit)
	if err != nil {
		return nil, DetailOut{}, toolErr(err)
	}
	return nil, DetailOut{Task: d.Task, Sessions: d.Sessions, Events: d.Events}, nil
}

func (t *tools) list(ctx context.Context, _ *mcp.CallToolRequest, a ListArgs) (*mcp.CallToolResult, TasksOut, error) {
	limit := a.Limit
	if limit <= 0 {
		limit = 50
	}
	tasks, err := t.svc.List(ctx, store.ListFilter{Status: domain.Status(a.Status), Project: a.Project, JiraKey: a.JiraKey, Text: a.Text, Limit: limit})
	if err != nil {
		return nil, TasksOut{}, toolErr(err)
	}
	return nil, TasksOut{Tasks: tasks}, nil
}

func (t *tools) update(ctx context.Context, _ *mcp.CallToolRequest, a UpdateArgs) (*mcp.CallToolResult, TaskOut, error) {
	id, err := parse(a.Task)
	if err != nil {
		return nil, TaskOut{}, err
	}
	task, err := t.svc.Update(ctx, id, service.UpdateInput{Title: a.Title, Description: a.Description, Project: a.Project,
		RepoPath: a.RepoPath, Branch: a.Branch, JiraKey: a.JiraKey}, actorOr(a.Actor, ""))
	if err != nil {
		return nil, TaskOut{}, toolErr(err)
	}
	return nil, TaskOut{Task: *task}, nil
}

func (t *tools) move(ctx context.Context, _ *mcp.CallToolRequest, a MoveArgs) (*mcp.CallToolResult, TaskOut, error) {
	id, err := parse(a.Task)
	if err != nil {
		return nil, TaskOut{}, err
	}
	st := domain.Status(a.Status)
	if (st == domain.StatusDone || st == domain.StatusWaiting) && strings.TrimSpace(a.Summary) == "" {
		return nil, TaskOut{}, toolErr(domain.NewValidation("summary is required when moving a task to %s", st))
	}
	task, err := t.svc.Move(ctx, id, st, nil, a.Summary, actorOr(a.Actor, ""))
	if err != nil {
		return nil, TaskOut{}, toolErr(err)
	}
	return nil, TaskOut{Task: *task}, nil
}

func (t *tools) note(ctx context.Context, _ *mcp.CallToolRequest, a NoteArgs) (*mcp.CallToolResult, OKOut, error) {
	id, err := parse(a.Task)
	if err != nil {
		return nil, OKOut{}, err
	}
	if _, err := t.svc.Note(ctx, id, a.Text, actorOr(a.Actor, "")); err != nil {
		return nil, OKOut{}, toolErr(err)
	}
	return nil, OKOut{OK: true, Message: "note added to " + domain.TaskKey(id)}, nil
}

func (t *tools) link(ctx context.Context, _ *mcp.CallToolRequest, a LinkArgs) (*mcp.CallToolResult, OKOut, error) {
	id, err := parse(a.Task)
	if err != nil {
		return nil, OKOut{}, err
	}
	created, err := t.svc.LinkSession(ctx, id, a.Session.input(), actorOr("", a.Session.Harness))
	if err != nil {
		return nil, OKOut{}, toolErr(err)
	}
	msg := "session linked to " + domain.TaskKey(id)
	if !created {
		msg = "session was already linked to " + domain.TaskKey(id)
	}
	return nil, OKOut{OK: true, Message: msg}, nil
}

func (t *tools) findBySession(ctx context.Context, _ *mcp.CallToolRequest, a FindArgs) (*mcp.CallToolResult, TasksOut, error) {
	tasks, err := t.svc.FindBySession(ctx, a.SessionID)
	if err != nil {
		return nil, TasksOut{}, toolErr(err)
	}
	return nil, TasksOut{Tasks: tasks}, nil
}

func (t *tools) jiraReport(ctx context.Context, _ *mcp.CallToolRequest, a JiraArgs) (*mcp.CallToolResult, OKOut, error) {
	id, err := parse(a.Task)
	if err != nil {
		return nil, OKOut{}, err
	}
	if err := t.svc.JiraReport(ctx, id, a.Summary, actorOr(a.Actor, "")); err != nil {
		return nil, OKOut{}, toolErr(err)
	}
	return nil, OKOut{OK: true, Message: "comment posted to Jira"}, nil
}
