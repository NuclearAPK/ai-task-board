# 0001. AI Task Board — personal kanban for AI coding sessions

Status: approved
Date: 2026-12-02

## 1. Problem

Work with AI coding agents is split across many sessions and several harnesses
(Claude Code, Codex, others). There is no single place that answers:
what tasks are open, which sessions worked on each task, which branch holds the
result, and what is left. Shared agent memory stores facts and decisions, but
not task state.

## 2. Goal

A small local service that keeps a personal kanban board of tasks and is
available to any MCP-capable harness, to scripts, and to a human in a browser.

## 3. Scope

In scope:

- One user, one machine. The service listens on `127.0.0.1` only.
- Tasks with statuses on a kanban board.
- Links from a task to agent sessions (any harness).
- MCP server for agents, REST API, web board.
- Optional Jira integration: a comment with the summary of done work.

Out of scope (v1):

- Multiple users, authentication, roles.
- Remote access, TLS.
- Two-way sync with Jira (statuses, fields, task creation in Jira).
- Subtasks, sprints, estimates, attachments.

## 4. Terms

- **Task** — a unit of work on the board.
- **Status** — board column: `backlog`, `in_progress`, `waiting`, `done`.
- **Session link** — a reference to one agent session that worked on a task:
  harness name, session id, optional title and URL.
- **Event** — an entry in the task history (created, moved, updated, session
  linked, note added, Jira comment sent).
- **Harness** — an agent host: `claude-code`, `codex`, etc. Free-form string.

## 5. Data model

Task:

| Field | Type | Notes |
|---|---|---|
| id | integer | auto, shown as `TB-<id>` |
| title | string | required, 1..200 chars |
| description | markdown | optional |
| status | enum | `backlog` by default |
| project | string | optional, free-form (repo or area name) |
| repo_path | string | optional, local path |
| branch | string | optional |
| jira_key | string | optional, format `[A-Z][A-Z0-9]+-\d+` |
| position | number | order inside a column |
| created_at, updated_at | timestamp | UTC |
| closed_at | timestamp | set when moved to `done`, cleared on reopen |

Session link: `task_id`, `harness`, `session_id`, `title`, `url`, `linked_at`.
Pair (`harness`, `session_id`) is unique per task.

Event: `task_id`, `kind`, `payload` (JSON), `actor` (harness or `web`),
`created_at`. Events are append-only.

## 6. Interfaces

### 6.1 MCP (streamable HTTP, `/mcp`)

| Tool | Purpose |
|---|---|
| `task_create` | create a task; optional `session` to link at once |
| `task_get` | task with session links and last N events |
| `task_list` | filter by status, project, jira_key, text |
| `task_update` | change title, description, project, branch, jira_key |
| `task_move` | change status (and optional position) |
| `task_note` | add a note to history (progress, decision, blocker) |
| `task_link_session` | link the current session to a task |
| `task_find_by_session` | find tasks linked to a session id |
| `task_jira_report` | post a "what was done" comment to the linked Jira issue |

Tool descriptions tell agents the workflow: at session start, find or create
the task and link the session; record notes on progress; move the task when
state changes.

### 6.2 REST (`/api/v1`)

CRUD for tasks, `POST /tasks/{id}/move`, `POST /tasks/{id}/notes`,
`POST /tasks/{id}/sessions`, `POST /tasks/{id}/jira-report`,
`GET /tasks/{id}/events`. JSON in, JSON out. Errors as
`{"error": {"code": "...", "message": "..."}}`.

### 6.3 Web board (`/`)

- Four columns, cards with title, `TB-id`, project, branch, Jira key, count of
  sessions.
- Drag-and-drop between and inside columns.
- Card view: description, sessions, history, edit form.
- Create task, filter by project and text.
- Works without a build step for the user (assets embedded in the binary).

## 7. Jira integration

- Enabled only when both are set: Jira base URL and personal access token
  (environment variables `TASKBOARD_JIRA_URL`, `TASKBOARD_JIRA_TOKEN`).
- The token is never stored in the database, logs, events, or API responses.
- A comment is posted only by an explicit call (`task_jira_report` or the
  button in the card), only for a task with a `jira_key`.
- The comment contains: summary of done work (text from the caller), branch,
  list of linked sessions. No automatic posting on status change.
- The Jira key comes only from the user's explicit statement in the session;
  agents must not guess it. Tool description states this.
- Result (success or Jira error) is written to task history.

## 8. Non-functional

- Single static binary in Go, data in SQLite (pure-Go driver, no CGO).
- Data file in the user config dir by default; path set by `TASKBOARD_DB`.
- Port `1940` by default, set by `TASKBOARD_ADDR`; bind to loopback only,
  refuse non-loopback address unless `--allow-remote` (not recommended).
- Supported platforms: Windows 10/11, Debian 12+, Ubuntu 22.04+, macOS;
  architectures amd64 and arm64.
- Data and config paths follow the platform: `%AppData%\ai-task-board` on Windows,
  XDG (`$XDG_DATA_HOME/ai-task-board`, default `~/.local/share/ai-task-board`) on
  Linux.
- Runs as a background process. Autostart: Task Scheduler on Windows,
  systemd user unit on Debian/Ubuntu (`ai-task-board.service`, shipped in the
  package), launchd on macOS.
- Schema migrations embedded, applied on start.
- Startup under 1 s, board of 1 000 tasks renders under 1 s.

## 9. Open-source requirements

- License: MIT.
- `README.md` (what, why, install, connect to Claude Code / Codex, screenshots),
  `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md` (Contributor Covenant 2.1),
  `SECURITY.md`, `CHANGELOG.md` (Keep a Changelog), issue and PR templates.
- CI on GitHub Actions: build, `go vet`, tests, `golangci-lint` on Windows,
  Ubuntu, macOS; smoke test of the `.deb` package in `debian:12` and
  `ubuntu:22.04` containers.
- Releases via GoReleaser: archives for Windows, Linux, macOS; `.deb` packages
  (amd64, arm64) with the systemd user unit.
- No company names, internal URLs, tokens, or personal data in the repository.

## 10. Acceptance criteria

**AC-1. Create task from agent**
Given the service is running and connected as MCP server
When an agent calls `task_create` with title and a session
Then the task appears in `backlog` with `TB-<id>`, the session is linked,
and the history has `created` and `session_linked` events.

**AC-2. Continue task in a new session**
Given task `TB-7` exists
When an agent in another harness calls `task_link_session` for `TB-7`
Then `TB-7` lists both sessions with their harness names.

**AC-3. Find task by session**
Given a session is linked to `TB-7`
When `task_find_by_session` is called with that session id
Then `TB-7` is returned.

**AC-4. Move on the board**
Given task `TB-7` in `in_progress`
When the user drags it to `done` in the browser
Then status is `done`, `closed_at` is set, an event with actor `web` is added,
and `task_list` from MCP returns the new status.

**AC-5. Reopen**
Given task in `done`
When it is moved to any other status
Then `closed_at` is cleared.

**AC-6. Jira report sent**
Given Jira URL and token are set and task has `jira_key = ABC-123`
When `task_jira_report` is called with a summary
Then a comment with the summary, branch and session list is added to `ABC-123`
and a `jira_comment_sent` event is recorded.

**AC-7. Jira not configured**
Given the token is not set
When `task_jira_report` is called
Then nothing is sent and the error `jira_not_configured` is returned.

**AC-8. No Jira key**
Given Jira is configured and the task has no `jira_key`
When `task_jira_report` is called
Then nothing is sent and the error `jira_key_missing` is returned.

**AC-9. Jira error**
Given Jira returns an error
When `task_jira_report` is called
Then the error is returned to the caller, a `jira_comment_failed` event is
recorded, and the token does not appear in the response, event, or log.

**AC-10. Loopback only**
Given `TASKBOARD_ADDR=0.0.0.0:1940` without `--allow-remote`
When the service starts
Then it exits with an error explaining the restriction.

**AC-11. Validation**
Given a request with empty title or invalid `jira_key`
When it is sent through MCP or REST
Then it is rejected with `validation_error` and nothing is changed.

**AC-12. Persistence**
Given tasks exist
When the service is restarted
Then all tasks, links and events are intact.

**AC-13. Debian/Ubuntu install**
Given a clean Debian 12 or Ubuntu 22.04 system
When the user installs the `.deb` package and runs
`systemctl --user enable --now ai-task-board`
Then the service answers on `127.0.0.1:1940`, data is stored under
`~/.local/share/ai-task-board`, and the service starts again after re-login.
