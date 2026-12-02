CREATE TABLE tasks (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    title       TEXT    NOT NULL,
    description TEXT    NOT NULL DEFAULT '',
    status      TEXT    NOT NULL DEFAULT 'backlog'
                CHECK (status IN ('backlog', 'in_progress', 'waiting', 'done')),
    project     TEXT    NOT NULL DEFAULT '',
    repo_path   TEXT    NOT NULL DEFAULT '',
    branch      TEXT    NOT NULL DEFAULT '',
    jira_key    TEXT    NOT NULL DEFAULT '',
    position    REAL    NOT NULL DEFAULT 0,
    created_at  TEXT    NOT NULL,
    updated_at  TEXT    NOT NULL,
    closed_at   TEXT
);

CREATE INDEX tasks_status_position_idx ON tasks (status, position);
CREATE INDEX tasks_project_idx ON tasks (project);
CREATE INDEX tasks_jira_key_idx ON tasks (jira_key);

CREATE TABLE session_links (
    task_id    INTEGER NOT NULL REFERENCES tasks (id) ON DELETE CASCADE,
    harness    TEXT    NOT NULL,
    session_id TEXT    NOT NULL,
    title      TEXT    NOT NULL DEFAULT '',
    url        TEXT    NOT NULL DEFAULT '',
    linked_at  TEXT    NOT NULL,
    PRIMARY KEY (task_id, harness, session_id)
);

CREATE INDEX session_links_session_idx ON session_links (session_id);

CREATE TABLE events (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id    INTEGER NOT NULL REFERENCES tasks (id) ON DELETE CASCADE,
    kind       TEXT    NOT NULL,
    payload    TEXT    NOT NULL DEFAULT '{}',
    actor      TEXT    NOT NULL DEFAULT '',
    created_at TEXT    NOT NULL
);

CREATE INDEX events_task_idx ON events (task_id, id);
