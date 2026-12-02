# 0002. Runner and agent dialog through tasks

Status: approved
Date: 2026-12-02
Depends on: [0001](0001-ai-task-board.md)

## 1. Problem

In v0.1.0 the board only records what agents do. The user cannot hand work to
an agent from the board, cannot see the agent's work in one place, and cannot
reply to an agent after reading its result. The board is also open to the whole
network without authentication, which blocks any feature that can start agents.

## 2. Goal

The user creates a task on the board, picks a harness and a repository, and a
runner on a machine with that harness starts an agent session for the task.
The whole interaction — agent messages, commands, file changes, results,
questions and the user's replies — is visible and continued inside the task.

## 3. Scope

The spec has three parts, delivered in this order. Each part is releasable.

- **Part A. Authentication** — board login, API/MCP tokens, runner tokens.
- **Part B. Runner protocol and event feed** — runner registration, task
  claiming, headless agent runs, events, resume, stop, limits.
- **Part C. Dialog in the web board** — run settings on a task, live feed,
  summary on close, reply to agent, stop button.

Out of scope (v0.2):

- Multi-user boards, roles, sharing.
- Runners on machines that cannot reach the board over HTTP(S).
- Interactive permission prompts relayed to the board (agents run under a
  fixed policy, see §6.4).
- Harnesses other than `claude-code` and `codex`.
- Automatic PR creation (the agent may do it itself if its policy allows).

## 4. Terms

- **Runner** — a process on the user's machine (`ai-task-board runner`) that
  executes tasks with a local harness CLI.
- **Run** — one headless invocation of a harness for a task: the first start or
  one resume. A task has many runs.
- **Agent session** — the harness conversation id; all runs of a task continue
  one agent session unless the user starts a new one.
- **Run event** — one item of the run feed: agent text, tool call, tool result,
  file change, error, final result.
- **Policy** — runner-side local settings: allowed repositories, allowed
  harnesses, permission mode, tool allowlist, limits. The board cannot change
  them.

## 5. Part A. Authentication

### 5.1 Model

- One owner account. Password set on first start or with
  `ai-task-board passwd`; stored as argon2id hash.
- **Web session**: login form, `HttpOnly`, `SameSite=Strict`, `Secure` when
  served over HTTPS; idle timeout 7 days. CSRF token on state-changing
  requests from the web board.
- **Personal tokens** for REST and MCP clients: `Authorization: Bearer tb_…`.
  Created and revoked in the web board; shown once; stored as SHA-256 hash.
  Each token has a name and optional scope `read` or `write`.
- **Runner tokens**: separate kind, scope `runner`, bound to a runner name.
  A runner token can only use runner endpoints (§6.2) and cannot create,
  edit or delete tasks.

### 5.2 Rules

- Authentication is required on every endpoint except `GET /healthz` and the
  login page.
- `--allow-remote` requires authentication to be configured; the service
  refuses to start on a non-loopback address without a password.
- Loopback without a password keeps working as in v0.1.0 (local-only mode),
  but runner endpoints are disabled in that mode.
- Tokens and passwords never appear in logs, events or API responses.
- Failed logins are rate limited (5 per minute per IP).

### 5.3 Migration from v0.1.0

- Existing MCP clients get `401` until a token is added to their config. The
  README shows the config for Claude Code (`--header "Authorization: Bearer …"`)
  and Codex (`http_headers` / `bearer_token_env_var`).

## 6. Part B. Runner protocol and event feed

### 6.1 Task run settings

New optional task fields, set on create or edit:

| Field | Meaning |
|---|---|
| `harness` | `claude-code` or `codex`; empty means "manual task, no runner" |
| `runner` | optional runner name; empty means any runner that matches |
| `repo_path` | existing field; must be in the runner's allowlist |
| `base_branch` | branch to start from, default: repository default branch |
| `model` | optional model id passed to the harness |
| `max_minutes` | per-run time limit, default 30 |
| `max_budget_usd` | optional per-run cost limit, claude-code only (`--max-budget-usd`); no default |

The cost reported by the harness (`total_cost_usd` in the claude-code result
event, token usage for codex) is shown in the feed for information only. It is
an estimate at API prices and does not reflect subscription billing.

A task with `harness` set and status `backlog` → `queued` (new status, shown
as a column only when non-empty) when the user presses **Run**.

### 6.2 Runner endpoints (runner token)

| Endpoint | Purpose |
|---|---|
| `POST /api/v1/runner/register` | runner name, version, OS, harnesses and repos it accepts (informational; the runner still enforces its own policy) |
| `POST /api/v1/runner/claim` | long-poll up to 30 s; returns one queued task matching the runner, with a lease of 60 s, or 204 |
| `POST /api/v1/runner/runs/{run}/heartbeat` | extend lease; response tells the runner if the user pressed **Stop** |
| `POST /api/v1/runner/runs/{run}/events` | append a batch of run events |
| `POST /api/v1/runner/runs/{run}/finish` | final state: `done`, `waiting` (agent asked a question), `failed`, `stopped`, with summary and agent session id |

- The runner only makes outbound requests. No inbound port on the user's
  machine.
- A task is claimed by one runner at a time. A lost lease (no heartbeat for
  60 s) marks the run `failed` with reason `runner_lost` and the task returns
  to `waiting`.

### 6.3 Run execution

1. The runner checks the task against its local policy: harness enabled,
   `repo_path` in the allowlist. Mismatch → finish `failed` with reason
   `policy_rejected`, nothing is executed.
2. It creates a git worktree for the task at
   `<repo>/.ai-task-board/worktrees/TB-<id>` on branch `tb/TB-<id>` from
   `base_branch` (reused on later runs).
3. It builds the prompt: task title, description, previous summary, the user's
   reply (for resumes), and the agent contract (§6.5).
4. It starts the harness in the worktree:
   - first run, claude-code: `claude -p --output-format stream-json --verbose
     --session-id <uuid> --permission-mode <policy> --allowedTools <policy>
     [--max-budget-usd <limit>] [--model <m>] "<prompt>"`
   - resume, claude-code: `claude -p --resume <session> --output-format
     stream-json --verbose … "<reply>"`
   - first run, codex: `codex exec --json -C <worktree> --sandbox <policy>
     [-m <m>] "<prompt>"`
   - resume, codex: `codex exec resume <session> --json "<reply>"`
5. It parses the JSON stream into run events, redacts secrets (§6.6), and
   sends them in batches at least every 2 s.
6. On exit it sends `finish` with the last agent message as summary and the
   state derived from the agent contract.
7. On **Stop** or time limit it terminates the process tree and finishes with
   `stopped` or `failed` (`time_limit`).

### 6.3.1 Automatic worktree cleanup

Worktrees and task branches live in the task's repository (`repo_path`). The
runner removes them automatically; no manual command is needed.

- Every 10 minutes and at runner start, for each worktree it created, the
  runner runs `git fetch --prune` in the repository and checks whether the
  task branch is merged into `base_branch`:
  - `tb/TB-<id>` is an ancestor of `origin/<base_branch>` (merge or
    fast-forward), or
  - the branch was pushed, its remote branch is gone after prune, and
    `git diff origin/<base_branch>...tb/TB-<id>` is empty (squash or rebase
    merge).
- If merged: `git worktree remove` and `git branch -d tb/TB-<id>`; a
  `worktree_removed` event is added to the task.
- Never removed: a worktree with uncommitted changes, a branch that is not
  merged, a task that is running or `queued`. Such worktrees older than
  14 days after the task was closed are reported once as a
  `worktree_stale` event; nothing is deleted.
- The runner never deletes remote branches.

### 6.4 Policy (runner-side config file)

```toml
board_url = "https://board.example.lan"
token_env = "AI_TASK_BOARD_RUNNER_TOKEN"
name = "workstation"
max_parallel = 1

[harness.claude-code]
enabled = true
permission_mode = "acceptEdits"
allowed_tools = ["Read", "Edit", "Write", "Grep", "Glob", "Bash(go test:*)", "Bash(git:*)"]

[harness.codex]
enabled = true
sandbox = "workspace-write"

[[repo]]
path = "C:/Sources/Projects/ai-task-board"
```

- Bypass modes (`bypassPermissions`, `--dangerously-bypass-approvals-and-sandbox`)
  are rejected by the runner config loader.
- The policy file is local only and is never sent to the board, except the
  informational list in `register`.

### 6.5 Agent contract

Appended to every prompt:

- Work only in the current directory (the worktree); commit to the current
  branch.
- End every run with a final message that starts with one of:
  `DONE:` + summary of what was done, or
  `QUESTION:` + what you need from the user.
- Do not wait for interactive input.

Runner mapping: `DONE:` → task `done`; `QUESTION:` → task `waiting`; neither →
task `waiting` with summary "Agent ended without a result marker".

### 6.6 Event feed

Run event: `run_id`, `seq`, `kind` (`agent_text`, `tool_call`, `tool_result`,
`file_change`, `error`, `result`), `payload` (JSON, truncated to 16 KB per
event), `created_at`.

- Tool results longer than 16 KB are truncated with a marker.
- Redaction before sending: values of known secret env vars, the runner token,
  strings matching common token patterns (`ghp_`, `github_pat_`, `sk-`,
  `xox[bp]-`, AWS keys, `Bearer …`), replaced by `[REDACTED]`.
- Events are append-only and ordered by `seq` per run.

## 7. Part C. Dialog in the web board

- Task form: harness, runner, base branch, model, limits; **Run** button.
- Card shows run state: queued, running (runner name, elapsed time), waiting,
  done, failed.
- **Conversation** tab in the task: runs in order; each run shows the user's
  message, then agent text, collapsed tool calls with results, file changes,
  and the final summary. Live updates while running (Server-Sent Events).
- **Summary on close**: the latest summary is shown at the top of the task.
  `task_move` to `done` or `waiting` from MCP requires a `summary` argument;
  the web board asks for one too.
- **Reply**: a text box under the conversation; sending it creates a resume
  run in the same agent session and moves the task to `queued`.
- **New session**: optional checkbox on reply to start a fresh agent session
  instead of resuming.
- **Stop** button while running.

## 8. Non-functional

- Runner is the same binary: `ai-task-board runner --config <file>`.
- Runner runs on Windows, Debian/Ubuntu, macOS; autostart as in 0001.
- One run per task at a time; `max_parallel` runs per runner.
- Feed of 5 000 events renders in under 1 s.
- Run events are kept with the task; deleting tasks is out of scope.

## 9. Acceptance criteria

### Part A

**AC-A1. Login required**
Given a password is set
When an unauthenticated request hits any endpoint except `/healthz` or login
Then it gets `401` (API/MCP) or a redirect to login (web).

**AC-A2. Personal token**
Given a `write` token
When a REST or MCP client sends `Authorization: Bearer <token>`
Then the request succeeds; after the token is revoked it gets `401`.

**AC-A3. Read-only token**
Given a `read` token
When it is used to create or move a task
Then the request is rejected with `403 forbidden`.

**AC-A4. Remote requires password**
Given no password is set
When the service starts with `--allow-remote`
Then it exits with an error explaining that a password is required.

**AC-A5. Runner token is limited**
Given a runner token
When it is used on `POST /api/v1/tasks`
Then the request is rejected with `403 forbidden`.

**AC-A6. Secrets never leak**
Given any request with a password or token
When it is logged, recorded as an event or echoed in an error
Then the secret does not appear.

**AC-A7. CSRF**
Given a logged-in web session
When a state-changing request comes without a valid CSRF token
Then it is rejected with `403`.

### Part B

**AC-B1. Claim and run**
Given a runner with `claude-code` enabled and the repository allowlisted
And a task with `harness=claude-code` in `queued`
When the runner claims it
Then a worktree on branch `tb/TB-<id>` is created, the harness starts there,
and the task becomes `in_progress` with the runner name.

**AC-B2. Policy rejects**
Given a task whose `repo_path` is not in the runner allowlist
When the runner claims it
Then nothing is executed and the run finishes `failed` with
`policy_rejected`.

**AC-B3. Events streamed**
Given a running task
When the agent produces text and tool calls
Then they appear in the task feed within 3 s, in order.

**AC-B4. Redaction**
Given a tool result containing `ghp_` + 36 characters
When the runner sends the event
Then the board stores `[REDACTED]` instead of the token.

**AC-B5. Done with summary**
Given the agent ends with `DONE: <text>`
When the run finishes
Then the task is `done` and its summary is `<text>`.

**AC-B6. Question**
Given the agent ends with `QUESTION: <text>`
When the run finishes
Then the task is `waiting` and its summary is `<text>`.

**AC-B7. Resume**
Given a task in `waiting` or `done` with an agent session
When the user sends a reply
Then the runner resumes the same agent session with the reply and a new run
appears in the feed.

**AC-B8. Stop**
Given a running task
When the user presses Stop
Then the runner terminates the harness process tree within 10 s and the run
finishes `stopped`.

**AC-B9. Runner lost**
Given a running task
When the runner sends no heartbeat for 60 s
Then the run is `failed` with `runner_lost` and the task is `waiting`.

**AC-B10. Time limit**
Given `max_minutes=1`
When a run exceeds 1 minute
Then the runner stops it and the run finishes `failed` with `time_limit`.

**AC-B11. Bypass modes refused**
Given a runner config with `permission_mode = "bypassPermissions"`
When the runner starts
Then it exits with a configuration error.

**AC-B12. Codex**
Given a task with `harness=codex`
When it runs and later is resumed
Then `codex exec --json` and `codex exec resume <session>` are used and the
feed shows the same kinds of events as for claude-code.

**AC-B13. Cleanup after merge**
Given task `TB-7` is `done` and branch `tb/TB-7` is merged into `base_branch`
(merge, fast-forward or squash with the remote branch deleted)
When the runner's cleanup check runs
Then the worktree and the local branch `tb/TB-7` are removed and a
`worktree_removed` event is added.

**AC-B14. Cleanup keeps unmerged work**
Given a task branch that is not merged, or a worktree with uncommitted changes
When the cleanup check runs
Then nothing is removed; after 14 days a single `worktree_stale` event is
added.

### Part C

**AC-C1. Run from the board**
Given a task with harness and repository set
When the user presses Run
Then the task moves to `queued` and the card shows the run state.

**AC-C2. Live conversation**
Given a running task is open in the browser
When new events arrive
Then they appear in the Conversation tab without reloading.

**AC-C3. Summary required**
Given an MCP client moves a task to `done` without `summary`
When `task_move` is called
Then it is rejected with `validation_error`.

**AC-C4. Reply**
Given a task in `waiting`
When the user writes a reply and sends it
Then the task becomes `queued` and the reply is the first item of the new run.

## 10. Open questions

1. Will sessions started by the runner with `claude -p` be visible in the
   Claude desktop app's Code tab? Check during Part B; if not, the board is
   the only place to view them (acceptable).

## 11. Decisions

- Agent contract uses text markers `DONE:` / `QUESTION:`; agents inside runs
  do not need an MCP connection to the board (decided 2026-12-02).
- No default cost limit; time limit is the default guard (decided 2026-12-02).
- Worktrees and local task branches are removed automatically after merge,
  never manually (§6.3.1, decided 2026-12-02).
