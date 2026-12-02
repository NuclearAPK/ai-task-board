# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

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

[Unreleased]: https://github.com/NuclearAPK/ai-task-board/compare/v0.2.0-alpha.1...HEAD
[0.2.0-alpha.1]: https://github.com/NuclearAPK/ai-task-board/compare/v0.1.0...v0.2.0-alpha.1
[0.1.0]: https://github.com/NuclearAPK/ai-task-board/releases/tag/v0.1.0
