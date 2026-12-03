// Package store persists tasks, session links and events in SQLite.
package store

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/NuclearAPK/ai-task-board/internal/domain"

	_ "modernc.org/sqlite" // pure-Go SQLite driver
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

const timeLayout = time.RFC3339Nano

// Store owns the database handle.
type Store struct {
	db *sql.DB
}

// Open opens (and creates) the database at path and applies migrations.
func Open(ctx context.Context, path string) (*Store, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("create data dir: %w", err)
		}
	}
	dsn := path + "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// Single writer keeps SQLite simple for a personal, local service.
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_version (version INTEGER NOT NULL)`); err != nil {
		return err
	}
	var current int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_version`).Scan(&current); err != nil {
		return err
	}
	names, err := fs.Glob(migrationsFS, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	// Table rebuilds (SQLite cannot alter CHECK constraints) need foreign keys
	// off; integrity is verified with foreign_key_check before each commit.
	if _, err := s.db.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return err
	}
	defer func() { _, _ = s.db.ExecContext(context.Background(), `PRAGMA foreign_keys = ON`) }()
	for _, name := range names {
		base := filepath.Base(name)
		v, err := strconv.Atoi(strings.SplitN(base, "_", 2)[0])
		if err != nil {
			return fmt.Errorf("bad migration name %s", base)
		}
		if v <= current {
			continue
		}
		body, err := migrationsFS.ReadFile(name)
		if err != nil {
			return err
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, string(body)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("%s: %w", base, err)
		}
		if err := foreignKeyCheck(ctx, tx); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("%s: %w", base, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_version (version) VALUES (?)`, v); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func foreignKeyCheck(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		return errors.New("foreign key violation after migration")
	}
	return rows.Err()
}

type queryer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Repo runs queries on the database or inside a transaction.
type Repo struct {
	q queryer
}

// Repo returns a repository bound to the database (no transaction).
func (s *Store) Repo() *Repo { return &Repo{q: s.db} }

// InTx runs fn in a transaction; it commits when fn returns nil.
func (s *Store) InTx(ctx context.Context, fn func(r *Repo) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(&Repo{q: tx}); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// ListFilter selects tasks.
type ListFilter struct {
	Status  domain.Status
	Project string
	JiraKey string
	Text    string
	Limit   int
}

const taskColumns = `id, title, description, status, project, repo_path, branch, jira_key, position, created_at, updated_at, closed_at,
	harness, runner, base_branch, model, max_minutes, max_budget_usd, summary`

// InsertTask inserts t and sets its ID and Key.
func (r *Repo) InsertTask(ctx context.Context, t *domain.Task) error {
	if t.MaxMinutes == 0 {
		t.MaxMinutes = 30
	}
	res, err := r.q.ExecContext(ctx, `INSERT INTO tasks
		(title, description, status, project, repo_path, branch, jira_key, position, created_at, updated_at, closed_at,
		 harness, runner, base_branch, model, max_minutes, max_budget_usd, summary)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.Title, t.Description, string(t.Status), t.Project, t.RepoPath, t.Branch, t.JiraKey, t.Position,
		fmtTime(t.CreatedAt), fmtTime(t.UpdatedAt), fmtTimePtr(t.ClosedAt),
		string(t.Harness), t.Runner, t.BaseBranch, t.Model, t.MaxMinutes, t.MaxBudgetUSD, t.Summary)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	t.ID = id
	t.Key = domain.TaskKey(id)
	return nil
}

// UpdateTask writes all mutable fields of t.
func (r *Repo) UpdateTask(ctx context.Context, t *domain.Task) error {
	if t.MaxMinutes == 0 {
		t.MaxMinutes = 30
	}
	res, err := r.q.ExecContext(ctx, `UPDATE tasks SET
		title = ?, description = ?, status = ?, project = ?, repo_path = ?, branch = ?, jira_key = ?,
		position = ?, updated_at = ?, closed_at = ?,
		harness = ?, runner = ?, base_branch = ?, model = ?, max_minutes = ?, max_budget_usd = ?, summary = ?
		WHERE id = ?`,
		t.Title, t.Description, string(t.Status), t.Project, t.RepoPath, t.Branch, t.JiraKey,
		t.Position, fmtTime(t.UpdatedAt), fmtTimePtr(t.ClosedAt),
		string(t.Harness), t.Runner, t.BaseBranch, t.Model, t.MaxMinutes, t.MaxBudgetUSD, t.Summary, t.ID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// GetTask loads a task by id.
func (r *Repo) GetTask(ctx context.Context, id int64) (*domain.Task, error) {
	row := r.q.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE id = ?`, id)
	t, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	return t, err
}

// ListTasks returns tasks ordered by status column, position and id.
func (r *Repo) ListTasks(ctx context.Context, f ListFilter) ([]domain.Task, error) {
	var where []string
	var args []any
	if f.Status != "" {
		where = append(where, "status = ?")
		args = append(args, string(f.Status))
	}
	if f.Project != "" {
		where = append(where, "project = ?")
		args = append(args, f.Project)
	}
	if f.JiraKey != "" {
		where = append(where, "jira_key = ?")
		args = append(args, f.JiraKey)
	}
	if f.Text != "" {
		where = append(where, "(title LIKE ? ESCAPE '\\' OR description LIKE ? ESCAPE '\\')")
		p := "%" + escapeLike(f.Text) + "%"
		args = append(args, p, p)
	}
	q := `SELECT ` + taskColumns + ` FROM tasks`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += ` ORDER BY CASE status WHEN 'backlog' THEN 0 WHEN 'queued' THEN 1 WHEN 'in_progress' THEN 2 WHEN 'waiting' THEN 3 ELSE 4 END, position, id`
	if f.Limit > 0 {
		q += " LIMIT " + strconv.Itoa(f.Limit)
	}
	rows, err := r.q.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []domain.Task{}
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// MaxPosition returns the largest position in a column, or 0.
func (r *Repo) MaxPosition(ctx context.Context, s domain.Status) (float64, error) {
	var p float64
	err := r.q.QueryRowContext(ctx, `SELECT COALESCE(MAX(position), 0) FROM tasks WHERE status = ?`, string(s)).Scan(&p)
	return p, err
}

// LinkSession inserts a link; it reports false if the link already exists.
func (r *Repo) LinkSession(ctx context.Context, l domain.SessionLink) (bool, error) {
	res, err := r.q.ExecContext(ctx, `INSERT INTO session_links (task_id, harness, session_id, title, url, linked_at)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (task_id, harness, session_id) DO NOTHING`,
		l.TaskID, l.Harness, l.SessionID, l.Title, l.URL, fmtTime(l.LinkedAt))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ListSessions returns links of a task, oldest first.
func (r *Repo) ListSessions(ctx context.Context, taskID int64) ([]domain.SessionLink, error) {
	rows, err := r.q.QueryContext(ctx, `SELECT task_id, harness, session_id, title, url, linked_at
		FROM session_links WHERE task_id = ? ORDER BY linked_at, harness, session_id`, taskID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []domain.SessionLink{}
	for rows.Next() {
		var l domain.SessionLink
		var at string
		if err := rows.Scan(&l.TaskID, &l.Harness, &l.SessionID, &l.Title, &l.URL, &at); err != nil {
			return nil, err
		}
		if l.LinkedAt, err = parseTime(at); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// CountSessions returns link counts per task id.
func (r *Repo) CountSessions(ctx context.Context) (map[int64]int, error) {
	rows, err := r.q.QueryContext(ctx, `SELECT task_id, COUNT(*) FROM session_links GROUP BY task_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// FindTaskIDsBySession returns ids of tasks linked to sessionID (any harness).
func (r *Repo) FindTaskIDsBySession(ctx context.Context, sessionID string) ([]int64, error) {
	rows, err := r.q.QueryContext(ctx, `SELECT DISTINCT task_id FROM session_links WHERE session_id = ? ORDER BY task_id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// AddEvent appends an event and sets its ID.
func (r *Repo) AddEvent(ctx context.Context, e *domain.Event) error {
	payload := []byte("{}")
	if len(e.Payload) > 0 {
		var err error
		if payload, err = json.Marshal(e.Payload); err != nil {
			return err
		}
	}
	res, err := r.q.ExecContext(ctx, `INSERT INTO events (task_id, kind, payload, actor, created_at) VALUES (?, ?, ?, ?, ?)`,
		e.TaskID, string(e.Kind), string(payload), e.Actor, fmtTime(e.CreatedAt))
	if err != nil {
		return err
	}
	e.ID, err = res.LastInsertId()
	return err
}

// ListEvents returns the last limit events of a task, newest first (limit<=0: all).
func (r *Repo) ListEvents(ctx context.Context, taskID int64, limit int) ([]domain.Event, error) {
	q := `SELECT id, task_id, kind, payload, actor, created_at FROM events WHERE task_id = ? ORDER BY id DESC`
	if limit > 0 {
		q += " LIMIT " + strconv.Itoa(limit)
	}
	rows, err := r.q.QueryContext(ctx, q, taskID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []domain.Event{}
	for rows.Next() {
		var e domain.Event
		var kind, payload, at string
		if err := rows.Scan(&e.ID, &e.TaskID, &kind, &payload, &e.Actor, &at); err != nil {
			return nil, err
		}
		e.Kind = domain.EventKind(kind)
		if payload != "" && payload != "{}" {
			if err := json.Unmarshal([]byte(payload), &e.Payload); err != nil {
				return nil, err
			}
		}
		if e.CreatedAt, err = parseTime(at); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

type scanner interface {
	Scan(dest ...any) error
}

func scanTask(s scanner) (*domain.Task, error) {
	var t domain.Task
	var status, created, updated, harness string
	var closed sql.NullString
	var budget sql.NullFloat64
	if err := s.Scan(&t.ID, &t.Title, &t.Description, &status, &t.Project, &t.RepoPath, &t.Branch,
		&t.JiraKey, &t.Position, &created, &updated, &closed,
		&harness, &t.Runner, &t.BaseBranch, &t.Model, &t.MaxMinutes, &budget, &t.Summary); err != nil {
		return nil, err
	}
	t.Harness = domain.Harness(harness)
	if budget.Valid {
		b := budget.Float64
		t.MaxBudgetUSD = &b
	}
	t.Key = domain.TaskKey(t.ID)
	t.Status = domain.Status(status)
	var err error
	if t.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	if t.UpdatedAt, err = parseTime(updated); err != nil {
		return nil, err
	}
	if closed.Valid {
		c, err := parseTime(closed.String)
		if err != nil {
			return nil, err
		}
		t.ClosedAt = &c
	}
	return &t, nil
}

func fmtTime(t time.Time) string { return t.UTC().Format(timeLayout) }

func fmtTimePtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return fmtTime(*t)
}

func parseTime(s string) (time.Time, error) { return time.Parse(timeLayout, s) }

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}
