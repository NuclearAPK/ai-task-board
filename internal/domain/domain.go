// Package domain defines tasks, statuses, session links and events.
package domain

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Status is a board column.
type Status string

// Board columns.
const (
	StatusBacklog    Status = "backlog"
	StatusQueued     Status = "queued"
	StatusInProgress Status = "in_progress"
	StatusWaiting    Status = "waiting"
	StatusDone       Status = "done"
)

// Statuses lists columns in board order.
var Statuses = []Status{StatusBacklog, StatusQueued, StatusInProgress, StatusWaiting, StatusDone}

// Valid reports whether s is a known status.
func (s Status) Valid() bool {
	for _, v := range Statuses {
		if s == v {
			return true
		}
	}
	return false
}

// Task is a unit of work on the board.
type Task struct {
	ID          int64      `json:"id"`
	Key         string     `json:"key"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Status      Status     `json:"status"`
	Project     string     `json:"project"`
	RepoPath    string     `json:"repo_path"`
	Branch      string     `json:"branch"`
	JiraKey     string     `json:"jira_key"`
	Position    float64    `json:"position"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	ClosedAt    *time.Time `json:"closed_at,omitempty"`

	// Run settings (spec 0002 §6.1). Empty Harness means a manual task.
	Harness      Harness  `json:"harness"`
	Runner       string   `json:"runner"`
	BaseBranch   string   `json:"base_branch"`
	Model        string   `json:"model"`
	MaxMinutes   int      `json:"max_minutes"`
	MaxBudgetUSD *float64 `json:"max_budget_usd,omitempty"`
	Summary      string   `json:"summary"`
}

// TaskKey formats the display key for an id.
func TaskKey(id int64) string { return "TB-" + strconv.FormatInt(id, 10) }

// ParseTaskKey accepts "TB-7", "tb-7" or "7".
func ParseTaskKey(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if len(s) >= 3 && strings.EqualFold(s[:3], "TB-") {
		s = s[3:]
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != s {
		return 0, NewValidation("invalid task key %q", s)
	}
	return id, nil
}

// SetStatus changes status and maintains ClosedAt (spec AC-4, AC-5).
func (t *Task) SetStatus(s Status, now time.Time) error {
	if !s.Valid() {
		return NewValidation("unknown status %q", s)
	}
	t.Status = s
	if s == StatusDone {
		if t.ClosedAt == nil {
			n := now
			t.ClosedAt = &n
		}
	} else {
		t.ClosedAt = nil
	}
	return nil
}

// Validate checks field constraints.
func (t *Task) Validate() error {
	if err := ValidateTitle(t.Title); err != nil {
		return err
	}
	if !t.Status.Valid() {
		return NewValidation("unknown status %q", t.Status)
	}
	if t.Harness != "" && !t.Harness.Valid() {
		return NewValidation("unknown harness %q", t.Harness)
	}
	if t.MaxMinutes != 0 && (t.MaxMinutes < 1 || t.MaxMinutes > 1440) {
		return NewValidation("max_minutes must be between 1 and 1440")
	}
	if t.MaxBudgetUSD != nil && *t.MaxBudgetUSD <= 0 {
		return NewValidation("max_budget_usd must be positive")
	}
	return ValidateJiraKey(t.JiraKey)
}

// ValidateTitle requires 1..200 characters after trimming.
func ValidateTitle(title string) error {
	n := utf8.RuneCountInString(strings.TrimSpace(title))
	if n == 0 {
		return NewValidation("title is required")
	}
	if n > 200 {
		return NewValidation("title is longer than 200 characters")
	}
	return nil
}

var jiraKeyRe = regexp.MustCompile(`^[A-Z][A-Z0-9]+-\d+$`)

// ValidateJiraKey accepts empty or PROJ-123.
func ValidateJiraKey(k string) error {
	if k == "" || jiraKeyRe.MatchString(k) {
		return nil
	}
	return NewValidation("invalid jira_key %q, expected format ABC-123", k)
}

// SessionLink references an agent session that worked on a task.
type SessionLink struct {
	TaskID    int64     `json:"task_id"`
	Harness   string    `json:"harness"`
	SessionID string    `json:"session_id"`
	Title     string    `json:"title"`
	URL       string    `json:"url"`
	LinkedAt  time.Time `json:"linked_at"`
}

// Validate checks required fields.
func (l SessionLink) Validate() error {
	if strings.TrimSpace(l.Harness) == "" {
		return NewValidation("session harness is required")
	}
	if strings.TrimSpace(l.SessionID) == "" {
		return NewValidation("session_id is required")
	}
	return nil
}

// EventKind is a history entry type.
type EventKind string

// Event kinds.
const (
	EventCreated           EventKind = "created"
	EventUpdated           EventKind = "updated"
	EventMoved             EventKind = "moved"
	EventNote              EventKind = "note"
	EventSessionLinked     EventKind = "session_linked"
	EventJiraCommentSent   EventKind = "jira_comment_sent"
	EventJiraCommentFailed EventKind = "jira_comment_failed"
)

// Event is an append-only history entry.
type Event struct {
	ID        int64          `json:"id"`
	TaskID    int64          `json:"task_id"`
	Kind      EventKind      `json:"kind"`
	Payload   map[string]any `json:"payload,omitempty"`
	Actor     string         `json:"actor"`
	CreatedAt time.Time      `json:"created_at"`
}

// Error codes returned by the API (spec §6.2).
const (
	CodeValidation        = "validation_error"
	CodeNotFound          = "not_found"
	CodeJiraNotConfigured = "jira_not_configured"
	CodeJiraKeyMissing    = "jira_key_missing"
	CodeJiraRequestFailed = "jira_request_failed"
	CodeInternal          = "internal_error"
)

// Error is a domain error with a stable code.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

// NewValidation builds a validation error.
func NewValidation(format string, a ...any) error {
	return &Error{Code: CodeValidation, Message: fmt.Sprintf(format, a...)}
}

// ErrNotFound is returned when a task does not exist.
var ErrNotFound = &Error{Code: CodeNotFound, Message: "task not found"}

// ErrJiraNotConfigured is returned when Jira URL or token is missing (AC-7).
var ErrJiraNotConfigured = &Error{Code: CodeJiraNotConfigured, Message: "jira integration is not configured: set TASKBOARD_JIRA_URL and TASKBOARD_JIRA_TOKEN"}

// ErrJiraKeyMissing is returned when the task has no jira_key (AC-8).
var ErrJiraKeyMissing = &Error{Code: CodeJiraKeyMissing, Message: "task has no jira_key"}

// CodeOf returns the error code, or internal_error.
func CodeOf(err error) string {
	var de *Error
	if errors.As(err, &de) {
		return de.Code
	}
	return CodeInternal
}
