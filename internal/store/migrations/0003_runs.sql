-- Rebuild tasks: new status 'queued' and run settings (spec 0002 §6.1).
CREATE TABLE tasks_new (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    title          TEXT    NOT NULL,
    description    TEXT    NOT NULL DEFAULT '',
    status         TEXT    NOT NULL DEFAULT 'backlog'
                   CHECK (status IN ('backlog', 'queued', 'in_progress', 'waiting', 'done')),
    project        TEXT    NOT NULL DEFAULT '',
    repo_path      TEXT    NOT NULL DEFAULT '',
    branch         TEXT    NOT NULL DEFAULT '',
    jira_key       TEXT    NOT NULL DEFAULT '',
    position       REAL    NOT NULL DEFAULT 0,
    created_at     TEXT    NOT NULL,
    updated_at     TEXT    NOT NULL,
    closed_at      TEXT,
    harness        TEXT    NOT NULL DEFAULT ''
                   CHECK (harness IN ('', 'claude-code', 'codex', 'deepseek')),
    runner         TEXT    NOT NULL DEFAULT '',
    base_branch    TEXT    NOT NULL DEFAULT '',
    model          TEXT    NOT NULL DEFAULT '',
    max_minutes    INTEGER NOT NULL DEFAULT 30 CHECK (max_minutes BETWEEN 1 AND 1440),
    max_budget_usd REAL    CHECK (max_budget_usd IS NULL OR max_budget_usd > 0),
    summary        TEXT    NOT NULL DEFAULT ''
);

INSERT INTO tasks_new (id, title, description, status, project, repo_path, branch, jira_key,
                       position, created_at, updated_at, closed_at)
SELECT id, title, description, status, project, repo_path, branch, jira_key,
       position, created_at, updated_at, closed_at
FROM tasks;

DROP TABLE tasks;
ALTER TABLE tasks_new RENAME TO tasks;

CREATE INDEX tasks_status_position_idx ON tasks (status, position);
CREATE INDEX tasks_project_idx ON tasks (project);
CREATE INDEX tasks_jira_key_idx ON tasks (jira_key);

-- Runners seen by the board (informational; policy lives on the runner).
CREATE TABLE runners (
    name       TEXT PRIMARY KEY,
    version    TEXT NOT NULL DEFAULT '',
    os         TEXT NOT NULL DEFAULT '',
    harnesses  TEXT NOT NULL DEFAULT '[]',
    repos      TEXT NOT NULL DEFAULT '[]',
    last_seen  TEXT NOT NULL
);

-- One headless harness invocation for a task.
CREATE TABLE runs (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id          INTEGER NOT NULL REFERENCES tasks (id) ON DELETE CASCADE,
    kind             TEXT    NOT NULL CHECK (kind IN ('start', 'resume', 'switch', 'handoff_note')),
    harness          TEXT    NOT NULL CHECK (harness IN ('claude-code', 'codex', 'deepseek')),
    state            TEXT    NOT NULL DEFAULT 'queued'
                     CHECK (state IN ('queued', 'claimed', 'running', 'done', 'waiting', 'failed', 'stopped')),
    reason           TEXT    NOT NULL DEFAULT '',
    message          TEXT    NOT NULL DEFAULT '',
    prompt           TEXT    NOT NULL DEFAULT '',
    resume_session   TEXT    NOT NULL DEFAULT '',
    runner_name      TEXT    NOT NULL DEFAULT '',
    agent_session_id TEXT    NOT NULL DEFAULT '',
    summary          TEXT    NOT NULL DEFAULT '',
    cost_usd         REAL,
    lease_until      TEXT,
    stop_requested   INTEGER NOT NULL DEFAULT 0,
    created_at       TEXT    NOT NULL,
    started_at       TEXT,
    finished_at      TEXT
);

CREATE INDEX runs_task_idx ON runs (task_id, id);
CREATE INDEX runs_state_idx ON runs (state, id);

CREATE TABLE run_events (
    run_id     INTEGER NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    seq        INTEGER NOT NULL,
    kind       TEXT    NOT NULL,
    payload    TEXT    NOT NULL DEFAULT '{}',
    created_at TEXT    NOT NULL,
    PRIMARY KEY (run_id, seq)
);

-- Agent sessions per harness for a task (harness switch, spec §6.7).
CREATE TABLE agent_sessions (
    task_id      INTEGER NOT NULL REFERENCES tasks (id) ON DELETE CASCADE,
    harness      TEXT    NOT NULL,
    session_id   TEXT    NOT NULL,
    created_at   TEXT    NOT NULL,
    last_used_at TEXT    NOT NULL,
    PRIMARY KEY (task_id, harness, session_id)
);
