# ai-task-board

[![CI](https://github.com/NuclearAPK/ai-task-board/actions/workflows/ci.yml/badge.svg)](https://github.com/NuclearAPK/ai-task-board/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

A personal kanban board for AI coding sessions.

`ai-task-board` is a small local service that keeps track of your tasks across
agent sessions and harnesses: Claude Code, Codex, or any other MCP client.
Each task remembers which sessions worked on it, which branch holds the result,
and what happened along the way. You see the same board in your browser.

## Features

- **Kanban board** in the browser: `backlog`, `in_progress`, `waiting`, `done`,
  drag-and-drop, task history, light and dark theme.
- **MCP server** (streamable HTTP at `/mcp`) so agents can create, find, move
  and annotate tasks. The server tells agents the workflow on connect.
- **REST API** at `/api/v1` for scripts and hooks.
- **Session links**: one task can be worked on by many sessions in different
  harnesses; find the task of the current session in one call.
- **Optional Jira integration**: post a "what was done" comment to the linked
  issue, only on explicit request.
- **Single static binary**, SQLite storage, no CGO, no Node build step.
- **Local only**: listens on `127.0.0.1` by default.
- Windows, Debian, Ubuntu and macOS; `.deb` packages with a systemd user unit.

## Install

Download a release from the
[Releases page](https://github.com/NuclearAPK/ai-task-board/releases), or build
from source with Go 1.26+:

```sh
go install github.com/NuclearAPK/ai-task-board/cmd/ai-task-board@latest
```

### Debian / Ubuntu

```sh
sudo apt install ./ai-task-board_<version>_amd64.deb
systemctl --user daemon-reload
systemctl --user enable --now ai-task-board
```

To keep it running when you are logged out: `sudo loginctl enable-linger $USER`.

### Windows

Unpack the zip to `%LOCALAPPDATA%\Programs\ai-task-board\`, then register
autostart for your user (no admin rights needed):

```powershell
.\packaging\windows\install-autostart.ps1
```

### macOS

```sh
sudo cp ai-task-board /usr/local/bin/
cp packaging/launchd/io.github.nuclearapk.ai-task-board.plist ~/Library/LaunchAgents/
launchctl load ~/Library/LaunchAgents/io.github.nuclearapk.ai-task-board.plist
```

Open <http://127.0.0.1:1940/>.

## Connect your agent

### Claude Code

```sh
claude mcp add --transport http --scope user ai-task-board http://127.0.0.1:1940/mcp
```

### Codex

Add to `~/.codex/config.toml`:

```toml
[mcp_servers.ai-task-board]
url = "http://127.0.0.1:1940/mcp"
```

### Other MCP clients

Use the streamable HTTP endpoint `http://127.0.0.1:1940/mcp`.

### Tell agents to use it

The server sends workflow instructions on connect. To make it a habit, add a
line to your global agent instructions (`CLAUDE.md`, `AGENTS.md`):

> At the start of every session, find or create the task in ai-task-board, link
> this session to it, and keep its status and notes up to date.

## MCP tools

| Tool | Purpose |
|---|---|
| `task_create` | Create a task, optionally linking the current session |
| `task_get` | Task with linked sessions and history |
| `task_list` | Filter by status, project, Jira key or text |
| `task_update` | Change title, description, project, repo path, branch, Jira key |
| `task_move` | Move to another column |
| `task_note` | Add a progress note, decision or blocker |
| `task_link_session` | Link a session to an existing task |
| `task_find_by_session` | Find the task of a session |
| `task_jira_report` | Post a "what was done" comment to Jira |

## Configuration

| Variable / flag | Default | Meaning |
|---|---|---|
| `TASKBOARD_ADDR`, `--addr` | `127.0.0.1:1940` | Listen address |
| `TASKBOARD_DB`, `--db` | platform data dir | SQLite file path |
| `--allow-remote` | off | Allow a non-loopback address (no auth, not recommended) |
| `TASKBOARD_JIRA_URL` | — | Jira base URL, for example `https://jira.example.com` |
| `TASKBOARD_JIRA_TOKEN` | — | Jira personal access token |

Default data directory: `%AppData%\ai-task-board` on Windows,
`~/.local/share/ai-task-board` on Linux (`$XDG_DATA_HOME` respected),
`~/Library/Application Support/ai-task-board` on macOS.

On Linux the systemd unit reads optional variables from
`~/.config/ai-task-board/env`.

### Jira

Jira is enabled only when both `TASKBOARD_JIRA_URL` and `TASKBOARD_JIRA_TOKEN`
are set. A comment is posted only when an agent calls `task_jira_report` or
you press **Report to Jira** on a card, and only for a task with a Jira key.
Agents are told to set the key only when you name the issue explicitly. The
token is never stored or logged.

## REST API

```sh
curl -X POST http://127.0.0.1:1940/api/v1/tasks \
  -H 'X-Actor: my-script' \
  -d '{"title":"Try ai-task-board","project":"demo"}'
```

| Method and path | Purpose |
|---|---|
| `GET /api/v1/tasks?status=&project=&jira_key=&q=&limit=` | List tasks |
| `POST /api/v1/tasks` | Create |
| `GET /api/v1/tasks/{id}?events=N` | Task with sessions and events |
| `PATCH /api/v1/tasks/{id}` | Update fields |
| `POST /api/v1/tasks/{id}/move` | `{"status":"done","position":1.5}` |
| `POST /api/v1/tasks/{id}/notes` | `{"text":"..."}` |
| `POST /api/v1/tasks/{id}/sessions` | `{"harness":"codex","session_id":"..."}` |
| `POST /api/v1/tasks/{id}/jira-report` | `{"summary":"..."}` |
| `GET /api/v1/tasks/{id}/events` | Full history |
| `GET /api/v1/sessions/{session_id}/tasks` | Tasks of a session |
| `GET /api/v1/meta` | Version and Jira status |

`{id}` accepts `TB-7` or `7`. Errors look like
`{"error":{"code":"validation_error","message":"..."}}`.

## Development

See [CONTRIBUTING.md](CONTRIBUTING.md), [the spec](specs/0001-ai-task-board.md)
and [the plan](specs/0001-ai-task-board.plan.md).

## Security

The service has no authentication and is meant for one user on one machine.
See [SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE)
