# 0001. AI Task Board — implementation plan

Spec: [0001-ai-task-board.md](0001-ai-task-board.md)
Status: approved

## Stack

| Concern | Choice | Why |
|---|---|---|
| Language | Go 1.26 (required by MCP SDK) | single static binary, cross-compile |
| DB | SQLite, `modernc.org/sqlite` | pure Go, no CGO, works on all targets |
| Migrations | embedded SQL files, own runner (`schema_version` table) | no extra dependency |
| HTTP | `net/http` (Go 1.22+ routing) | stdlib is enough |
| MCP | `github.com/modelcontextprotocol/go-sdk`, streamable HTTP | official SDK |
| Web UI | `html/template` + htmx + SortableJS, vendored, `embed` | no Node build step |
| Config | env vars + flags | spec §8 |
| Lint | `golangci-lint` | spec §9 |
| Release | GoReleaser + nfpm (`.deb`) | spec §9 |

## Layout

```
cmd/ai-task-board/main.go        flags, config, wiring, graceful shutdown
internal/config/              env/flags, platform paths, loopback check
internal/domain/              Task, Status, SessionLink, Event, validation
internal/store/               SQLite repo, migrations (migrations/*.sql)
internal/service/             use cases: create, move, update, note, link, find, report
internal/jira/                REST client, comment builder, token redaction
internal/api/                 REST handlers /api/v1, error envelope
internal/mcpserver/           MCP tools -> service
internal/web/                 board handlers, templates/, static/
packaging/                    systemd unit, launchd plist, Windows task XML, nfpm scripts
docs/                         install, connect-harness, autostart
.github/                      workflows, issue/PR templates
```

Rule: `api`, `mcpserver`, `web` call only `service`; `service` uses `store`
and `jira` through interfaces; `domain` has no dependencies.

## Steps

Each step: small set of files, `go build`, `go vet`, targeted tests, commit.

1. **Skeleton and OSS files.** `go.mod` (`github.com/NuclearAPK/ai-task-board`),
   `main.go` with `/healthz`, `LICENSE` (MIT), `README.md` draft,
   `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md`, `SECURITY.md`, `CHANGELOG.md`,
   `.gitignore`, `.editorconfig`. Create public GitHub repo, push.
2. **Config.** Env/flags, platform data dir (Windows `%AppData%`, Linux XDG,
   macOS `~/Library/Application Support`), loopback check with
   `--allow-remote`. Tests: AC-10, path resolution per OS.
3. **Domain.** Types, status enum, transitions (`closed_at` rules), validation
   (title, jira_key regex). Tests: AC-5, AC-11 at domain level.
4. **Store.** Migration `0001_init.sql` (tasks, session_links, events),
   repository methods, transactions (task change + event in one tx).
   Tests on temp DB: CRUD, unique session link, AC-12 (reopen DB).
5. **Service.** Use cases with event recording and actor. Tests: AC-1..AC-5
   against real store.
6. **Jira client.** `POST /rest/api/2/issue/{key}/comment`, Bearer PAT,
   timeout 10 s, comment text builder, error mapping, token redaction.
   Service method `JiraReport`. Tests with `httptest`: AC-6..AC-9.
7. **REST API.** Handlers, error envelope, JSON validation.
   Tests with `httptest`: main routes, AC-11 via REST.
8. **MCP server.** Tools from spec §6.1 at `/mcp`, descriptions with the agent
   workflow and "never guess jira_key". Tests via SDK in-memory client:
   AC-1..AC-3, AC-7.
9. **Web board.** Columns, cards, drag-and-drop (`POST .../move`), card view,
   create/edit form, filters. Manual check in browser + handler tests: AC-4.
10. **Packaging.** systemd user unit, launchd plist, Windows Task Scheduler
    script, `.goreleaser.yaml` with nfpm `.deb` (amd64, arm64).
    Local `goreleaser release --snapshot --clean`.
11. **CI.** Workflows: lint/test matrix (windows, ubuntu, macos); `.deb`
    smoke test in `debian:12` and `ubuntu:22.04` (AC-13 without re-login part);
    release on tag. Issue and PR templates.
12. **Docs and v0.1.0.** README (install per OS, connect Claude Code and Codex,
    screenshot), `docs/`, CHANGELOG entry, tag `v0.1.0`.

After v0.1.0 (outside this repo): local install, add MCP server to Claude Code
and Codex configs, memory rule "each session finds or creates its task".

## Risks

- MCP Go SDK API changes — pin version, keep tools thin.
- Windows autostart without admin rights — use per-user scheduled task.
- AC-13 "after re-login" is checked manually, CI covers install and start.
