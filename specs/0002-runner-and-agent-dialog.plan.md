# 0002. Runner and agent dialog — implementation plan

Spec: [0002-runner-and-agent-dialog.md](0002-runner-and-agent-dialog.md)
Status: approved

Each step: few files, `go build`, `go vet`, targeted tests, `golangci-lint`,
commit. Release after each part: A → v0.2.0-alpha.1, B → alpha.2,
C → v0.2.0.

## New dependencies

| Need | Choice |
|---|---|
| Password hash | `golang.org/x/crypto/argon2` |
| Runner config | `github.com/BurntSushi/toml` |

Everything else stays on the standard library (SSE via `net/http` flushing).

## Layout additions

```
internal/auth/        passwords, sessions, tokens, CSRF, middleware
internal/runs/        run and run-event model, lease logic (domain-level)
internal/runner/      runner client: config, policy, claim loop, harness adapters,
                      stream parsers, redaction, worktree manager, cleanup
internal/runner/harness/claude.go, codex.go, deepseek.go
internal/handoff/     handoff builder (server side)
cmd/ai-task-board/    subcommands: serve (default), passwd, token, runner
```

## Part A. Authentication

1. **Migration 0002_auth.sql** — `owner` (password hash), `web_sessions`,
   `api_tokens` (name, kind, scope, hash, runner name, created, last used,
   revoked). Store methods + tests.
2. **auth package** — argon2id hash/verify, token generation (`tb_` +
   32 random bytes base62), SHA-256 lookup, session create/validate/expire,
   CSRF token, login rate limiter. Unit tests (AC-A6 redaction helpers).
3. **Middleware and routes** — `Authenticate` for `/api`, `/mcp`, web;
   scopes `read`/`write`/`runner`; `/healthz` and `/login` public; local-only
   mode when no password on loopback; runner endpoints disabled there.
   Tests: AC-A1, AC-A2, AC-A3, AC-A5, AC-A7.
4. **CLI** — `ai-task-board passwd` (prompt without echo), `token create|list|
   revoke`; config check: `--allow-remote` without password exits (AC-A4).
5. **Web** — login page, logout, settings panel with token list/create/revoke,
   CSRF header in `app.js`. Browser check.
6. **Docs and release A** — README: enabling auth, MCP config with header for
   Claude Code and Codex; CHANGELOG; tag `v0.2.0-alpha.1`.

## Part B. Runner protocol and event feed

7. **Migration 0003_runs.sql** — task run fields (`harness`, `runner`,
   `base_branch`, `model`, `max_minutes`, `max_budget_usd`, `summary`,
   `agent_session_id`), status `queued`, tables `runners`, `runs`
   (state, lease_until, stop_requested, reason), `run_events` (run_id, seq,
   kind, payload). Domain + store + tests.
8. **Server runner endpoints** — register, claim (long-poll 30 s, atomic
   claim with lease), heartbeat (returns stop flag), events (batch, ordered
   seq), finish (state mapping to task status, summary). Lease reaper
   goroutine: AC-B9. Tests with httptest: claim exclusivity, finish mapping.
9. **Runner config and policy** — TOML loader, validation, bypass modes
   rejected (AC-B11), allowlist checks (AC-B2). Unit tests.
10. **Worktree manager** — create/reuse `tb/TB-<id>` worktree from
    `base_branch`; cleanup check (fetch --prune, ancestor or squash detection,
    dirty check, stale report). Tests on temp git repos: AC-B13, AC-B14.
11. **Harness adapters and stream parsers** — build claude/codex/deepseek
    commands for first run and resume; parse claude `stream-json`, codex
    `--json` and `dsh --json` into run events; detect `DONE:`/`QUESTION:`/
    `HANDOFF:`; take session id. Tests on recorded fixture streams (no real
    harness in CI): AC-B5, AC-B6, AC-B12, AC-B15 (command shape).
12. **Redaction** — secret patterns, env values, runner token; applied to
    every event before send. Tests: AC-B4.
13. **Runner loop** — register, claim, run with time limit and process-tree
    kill (Windows job object / Unix process group), heartbeat with stop,
    batched event upload every 2 s, finish, `max_parallel`. Integration test
    with a fake harness binary: AC-B1, AC-B3, AC-B7, AC-B8, AC-B10.
13a. **Harness switch** — migration for per-harness agent sessions on a task;
    handoff builder (summaries, condensed conversation, git state from the
    runner, 60 000-char limit with oldest-first trimming); graceful switch
    run for `HANDOFF:`; resume-previous with delta; `harness_switched` event.
    Tests: AC-B16, AC-B17, AC-B18, AC-B19.
14. **Manual check with real harnesses** — run one task each with
    claude-code, codex and deepseek on this machine against a local board,
    then switch claude-code → codex → deepseek on one task; record whether
    runner sessions show in the desktop app (spec open question 1).
15. **Packaging and release B** — runner autostart (systemd user unit,
    launchd, Windows task) with config path; sample `runner.toml`; docs;
    tag `v0.2.0-alpha.2`.

## Part C. Dialog in the web board

16. **MCP and REST changes** — `task_move` requires `summary` for
    `done`/`waiting` (AC-C3); run fields in create/update; `POST
    /tasks/{id}/run`, `/reply`, `/stop`; `GET /tasks/{id}/runs` and
    `/runs/{run}/events`. Tests.
17. **SSE** — `GET /api/v1/tasks/{id}/stream` pushes new run events and state
    changes. Test with httptest client.
17a. **Design** — design tokens and component inventory; desktop, tablet and
    phone mockups of board, task view and conversation as a published page;
    user approval before step 18.
18. **Web UI** — rebuild the front end as ES modules on the approved design:
    responsive layouts (AC-C5, AC-C6), long-press "Move to" sheet (AC-C7),
    theme toggle (AC-C8), markdown rendering (safe subset), keyboard
    shortcuts, empty/loading/error states, reduced motion; run settings in task form, Run button (AC-C1), run state on
    card, `queued` column when non-empty, summary block, Conversation tab with
    collapsible tool calls (AC-C2), reply box with "new session" checkbox
    and harness selector (graceful switch, resume previous) (AC-C4), handoff
    view in the feed, Stop button. Browser check at 375, 768 and 1440 px in both themes, axe-core audit
    (AC-C9), 5 000-event render check.
19. **Docs and release v0.2.0** — README sections for runner and dialog,
    CHANGELOG, tag `v0.2.0`, update the deployed board after the user's OK.

## Risks

- Harness JSON stream formats change between versions → parsers tolerate
  unknown event types; fixture tests pinned to recorded versions
  (claude 2.1.325, codex 0.99.0, dsh 0.2.2-rc.5). dsh is a release
  candidate: its event format is the most likely to change.
- Process-tree kill on Windows → job objects; covered by the fake-harness
  integration test on the Windows CI runner.
- Enabling auth breaks the current MCP connections → release A docs and
  updated Claude Code / Codex configs on this machine in the same step.
