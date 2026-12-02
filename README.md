# task-board

A personal kanban board for AI coding sessions.

`task-board` is a small local service that keeps track of your tasks across
agent sessions and harnesses (Claude Code, Codex, and any other MCP client).
Each task remembers which sessions worked on it, which branch holds the result,
and what happened along the way.

> **Status:** early development. See [the spec](specs/0001-task-board.md) and
> [the plan](specs/0001-task-board.plan.md).

## Features (planned for v0.1.0)

- Kanban board in the browser: `backlog`, `in_progress`, `waiting`, `done`.
- MCP server so agents can create, find, move and annotate tasks.
- REST API for scripts and hooks.
- Links from a task to every session that touched it, in any harness.
- Optional Jira integration: post a "what was done" comment on request.
- Single static binary, SQLite storage, listens on `127.0.0.1` only.
- Windows, Debian, Ubuntu and macOS; `.deb` packages with a systemd user unit.

## Quick start

```sh
go run ./cmd/task-board
curl http://127.0.0.1:1940/healthz
```

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Please follow the
[Code of Conduct](CODE_OF_CONDUCT.md). Report vulnerabilities as described in
[SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE)
