# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.2.3] - 2026-12-04

### Fixed

- Worktree cleanup no longer keeps a merged worktree because of
  `mcp-server.log` left by a harness MCP server; other untracked files still
  keep it.

## [0.2.2] - 2026-12-03

### Fixed

- Windows runner autostart: the scheduled task now runs `start-runner.ps1`,
  which reads `AI_TASK_BOARD_RUNNER_TOKEN` from the registry (a variable set
  after logon used to be invisible to the task) and logs to
  `%LOCALAPPDATA%\ai-task-board\runner.log` through cmd (Windows PowerShell
  5.1 stopped on the first stderr line). Default runner config on Windows is
  `%USERPROFILE%\.config\ai-task-board\runner.toml`.

## [0.2.1] - 2026-12-03

### Added

- Settings on the web board can create runner tokens (type "runner"); the
  token name becomes the runner name.

## [0.2.0] - 2026-12-03

### Added

- Responsive web board for desktop, tablet and phone: status tabs and swipe
  on phones, two snapping columns on tablets, long-press "Move to…" sheet on
  touch, light/dark theme toggle remembered per browser, keyboard shortcuts.
- Agent conversation in the task: user messages, agent text (safe markdown),
  collapsible tool calls with results, file changes, results and questions,
  harness-switch dividers with the handoff text; live updates over
  Server-Sent Events (`GET /api/v1/tasks/{id}/stream`).
- Reply box: continue the session, start a new one, or switch harness with
  graceful handoff or a return to the earlier session; Run and Stop buttons;
  run settings in task details.
- Active run badges on board cards (`active_runs` in the task list).

### Changed

- `task_move` over MCP requires a `summary` when moving to `done` or
  `waiting`; REST and the web board accept an optional `summary`.
- Front end rebuilt as ES modules with design tokens; no inline styles
  (CSP `style-src 'self'`).

## [0.2.0-alpha.2] - 2026-12-02

### Added

- Runner (`ai-task-board runner --config`): claims tasks from the board, runs
  Claude Code, Codex or DeepSeek Harness headless in a per-task git worktree,
  streams events with secret redaction, heartbeats, stop, time limit.
- Local runner policy: allowed harnesses and repositories, permission modes;
  bypass modes are refused.
- Agent contract: runs end with `DONE:` or `QUESTION:`; task moves to `done`
  or `waiting` with the summary.
- Reply resumes the same agent session; harness switch with a context
  handoff, graceful switch with a `HANDOFF:` note, resume of an earlier
  session with a delta.
- Automatic removal of worktrees and task branches after merge (merge,
  fast-forward, squash).
- Task status `queued`; task run settings; run endpoints; runner autostart
  files for systemd, launchd and Windows.

## [0.2.0-alpha.1] - 2026-12-02

### Added

- Owner password (`ai-task-board passwd`), sign-in page, browser sessions with
  CSRF protection and rate-limited sign-in.
- API tokens with `read` / `write` scopes and runner tokens; manage them in
  Settings or with `ai-task-board token create|list|revoke`.
- Security headers on web pages.

### Changed

- **Breaking:** once a password is set, REST and MCP clients need
  `Authorization: Bearer <token>`. Without a password the board works only on
  loopback (local mode), as before.
- `--allow-remote` now requires a password.

## [0.1.0] - 2026-12-02

### Added

- Kanban board in the browser with drag-and-drop, task details and history.
- MCP server over streamable HTTP with nine task tools and agent workflow
  instructions.
- REST API `/api/v1` with a uniform error envelope.
- Session links: many sessions from different harnesses per task, lookup by
  session id.
- Optional Jira integration: "what was done" comment on explicit request,
  token redaction.
- SQLite storage with embedded migrations, platform data directories.
- Loopback-only listening by default, `--allow-remote` to override.
- Packages: archives for Windows, Linux, macOS; `.deb` with a systemd user
  unit; launchd and Windows autostart helpers.
- CI: tests on Windows, Ubuntu, macOS, lint, `.deb` smoke tests on Debian 12
  and Ubuntu 22.04.

[Unreleased]: https://github.com/NuclearAPK/ai-task-board/compare/v0.2.3...HEAD
[0.2.3]: https://github.com/NuclearAPK/ai-task-board/compare/v0.2.2...v0.2.3
[0.2.2]: https://github.com/NuclearAPK/ai-task-board/compare/v0.2.1...v0.2.2
[0.2.1]: https://github.com/NuclearAPK/ai-task-board/compare/v0.2.0...v0.2.1
[0.2.0]: https://github.com/NuclearAPK/ai-task-board/compare/v0.2.0-alpha.2...v0.2.0
[0.2.0-alpha.2]: https://github.com/NuclearAPK/ai-task-board/compare/v0.2.0-alpha.1...v0.2.0-alpha.2
[0.2.0-alpha.1]: https://github.com/NuclearAPK/ai-task-board/compare/v0.1.0...v0.2.0-alpha.1
[0.1.0]: https://github.com/NuclearAPK/ai-task-board/releases/tag/v0.1.0
