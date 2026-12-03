package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
)

// ErrRunNotFound is returned for unknown run ids.
var ErrRunNotFound = &domain.Error{Code: domain.CodeNotFound, Message: "run not found"}

// UpsertRunner records a runner registration.
func (r *Repo) UpsertRunner(ctx context.Context, info domain.RunnerInfo) error {
	h, err := json.Marshal(info.Harnesses)
	if err != nil {
		return err
	}
	repos, err := json.Marshal(info.Repos)
	if err != nil {
		return err
	}
	_, err = r.q.ExecContext(ctx, `INSERT INTO runners (name, version, os, harnesses, repos, last_seen) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (name) DO UPDATE SET version = excluded.version, os = excluded.os, harnesses = excluded.harnesses,
		repos = excluded.repos, last_seen = excluded.last_seen`,
		info.Name, info.Version, info.OS, string(h), string(repos), fmtTime(info.LastSeen))
	return err
}

// TouchRunner updates last_seen.
func (r *Repo) TouchRunner(ctx context.Context, name string, now time.Time) error {
	_, err := r.q.ExecContext(ctx, `UPDATE runners SET last_seen = ? WHERE name = ?`, fmtTime(now), name)
	return err
}

// ListRunners returns registered runners, most recently seen first.
func (r *Repo) ListRunners(ctx context.Context) ([]domain.RunnerInfo, error) {
	rows, err := r.q.QueryContext(ctx, `SELECT name, version, os, harnesses, repos, last_seen FROM runners ORDER BY last_seen DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []domain.RunnerInfo{}
	for rows.Next() {
		var info domain.RunnerInfo
		var h, repos, seen string
		if err := rows.Scan(&info.Name, &info.Version, &info.OS, &h, &repos, &seen); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(h), &info.Harnesses); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(repos), &info.Repos); err != nil {
			return nil, err
		}
		if info.LastSeen, err = parseTime(seen); err != nil {
			return nil, err
		}
		out = append(out, info)
	}
	return out, rows.Err()
}

const runColumns = `id, task_id, kind, harness, state, reason, message, prompt, resume_session, runner_name,
	agent_session_id, summary, cost_usd, lease_until, stop_requested, created_at, started_at, finished_at,
	switch_to, switch_message`

// CreateRun inserts a run and sets its ID.
func (r *Repo) CreateRun(ctx context.Context, run *domain.Run) error {
	if run.State == "" {
		run.State = domain.RunQueued
	}
	res, err := r.q.ExecContext(ctx, `INSERT INTO runs (task_id, kind, harness, state, message, prompt, resume_session, created_at,
		switch_to, switch_message) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		run.TaskID, string(run.Kind), string(run.Harness), string(run.State), run.Message, run.Prompt, run.ResumeSession,
		fmtTime(run.CreatedAt), string(run.SwitchTo), run.SwitchMessage)
	if err != nil {
		return err
	}
	run.ID, err = res.LastInsertId()
	return err
}

// GetRun loads a run.
func (r *Repo) GetRun(ctx context.Context, id int64) (*domain.Run, error) {
	run, err := scanRun(r.q.QueryRowContext(ctx, `SELECT `+runColumns+` FROM runs WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrRunNotFound
	}
	return run, err
}

// ActiveRun returns the queued/claimed/running run of a task, if any.
func (r *Repo) ActiveRun(ctx context.Context, taskID int64) (*domain.Run, error) {
	run, err := scanRun(r.q.QueryRowContext(ctx, `SELECT `+runColumns+` FROM runs
		WHERE task_id = ? AND state IN ('queued', 'claimed', 'running') ORDER BY id DESC LIMIT 1`, taskID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return run, err
}

// LastRun returns the latest run of a task, if any.
func (r *Repo) LastRun(ctx context.Context, taskID int64) (*domain.Run, error) {
	run, err := scanRun(r.q.QueryRowContext(ctx, `SELECT `+runColumns+` FROM runs WHERE task_id = ? ORDER BY id DESC LIMIT 1`, taskID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return run, err
}

// ActiveRuns returns queued, claimed and running runs of all tasks.
func (r *Repo) ActiveRuns(ctx context.Context) ([]domain.Run, error) {
	return r.queryRuns(ctx, `SELECT `+runColumns+` FROM runs WHERE state IN ('queued', 'claimed', 'running') ORDER BY id`)
}

// ListRuns returns the runs of a task, oldest first.
func (r *Repo) ListRuns(ctx context.Context, taskID int64) ([]domain.Run, error) {
	return r.queryRuns(ctx, `SELECT `+runColumns+` FROM runs WHERE task_id = ? ORDER BY id`, taskID)
}

// ClaimNext atomically claims the oldest queued run this runner may take:
// its harness is in harnesses and the task is not pinned to another runner.
// It returns nil when nothing matches. Must be called inside InTx.
func (r *Repo) ClaimNext(ctx context.Context, runner string, harnesses []domain.Harness, leaseUntil time.Time) (*domain.Run, error) {
	if len(harnesses) == 0 {
		return nil, nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(harnesses)), ",")
	args := []any{}
	for _, h := range harnesses {
		args = append(args, string(h))
	}
	args = append(args, runner)
	var id int64
	err := r.q.QueryRowContext(ctx, `SELECT runs.id FROM runs JOIN tasks ON tasks.id = runs.task_id
		WHERE runs.state = 'queued' AND runs.harness IN (`+ph+`) AND (tasks.runner = '' OR tasks.runner = ?)
		ORDER BY runs.id LIMIT 1`, args...).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	res, err := r.q.ExecContext(ctx, `UPDATE runs SET state = 'claimed', runner_name = ?, lease_until = ?
		WHERE id = ? AND state = 'queued'`, runner, fmtTime(leaseUntil), id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, nil // lost a race; the caller polls again
	}
	return r.GetRun(ctx, id)
}

// ExtendLease moves lease_until and returns whether a stop was requested.
// The run must belong to runner and be claimed or running.
func (r *Repo) ExtendLease(ctx context.Context, runID int64, runner string, until time.Time) (stop bool, err error) {
	res, err := r.q.ExecContext(ctx, `UPDATE runs SET lease_until = ?
		WHERE id = ? AND runner_name = ? AND state IN ('claimed', 'running')`, fmtTime(until), runID, runner)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, ErrRunNotFound
	}
	var s int
	err = r.q.QueryRowContext(ctx, `SELECT stop_requested FROM runs WHERE id = ?`, runID).Scan(&s)
	return s == 1, err
}

// MarkRunning moves a claimed run to running.
func (r *Repo) MarkRunning(ctx context.Context, runID int64, runner string, now time.Time) error {
	res, err := r.q.ExecContext(ctx, `UPDATE runs SET state = 'running', started_at = COALESCE(started_at, ?)
		WHERE id = ? AND runner_name = ? AND state IN ('claimed', 'running')`, fmtTime(now), runID, runner)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrRunNotFound
	}
	return nil
}

// FinishRun stores the final state of an active run.
func (r *Repo) FinishRun(ctx context.Context, run *domain.Run, now time.Time) error {
	res, err := r.q.ExecContext(ctx, `UPDATE runs SET state = ?, reason = ?, summary = ?, agent_session_id = ?,
		cost_usd = ?, finished_at = ?, lease_until = NULL
		WHERE id = ? AND state IN ('queued', 'claimed', 'running')`,
		string(run.State), run.Reason, run.Summary, run.AgentSessionID, run.CostUSD, fmtTime(now), run.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrRunNotFound
	}
	return nil
}

// RequestStop flags an active run for stopping. A queued run is stopped at once.
func (r *Repo) RequestStop(ctx context.Context, runID int64, now time.Time) error {
	if _, err := r.q.ExecContext(ctx, `UPDATE runs SET state = 'stopped', reason = 'stopped before start', finished_at = ?
		WHERE id = ? AND state = 'queued'`, fmtTime(now), runID); err != nil {
		return err
	}
	_, err := r.q.ExecContext(ctx, `UPDATE runs SET stop_requested = 1 WHERE id = ? AND state IN ('claimed', 'running')`, runID)
	return err
}

// ExpiredRuns returns claimed/running runs whose lease ended before now.
func (r *Repo) ExpiredRuns(ctx context.Context, now time.Time) ([]domain.Run, error) {
	return r.queryRuns(ctx, `SELECT `+runColumns+` FROM runs
		WHERE state IN ('claimed', 'running') AND lease_until IS NOT NULL AND lease_until < ? ORDER BY id`, fmtTime(now))
}

// AppendRunEvents stores events; already stored (run_id, seq) pairs are ignored,
// so a runner can safely resend a batch after a network error.
func (r *Repo) AppendRunEvents(ctx context.Context, events []domain.RunEvent) (int, error) {
	n := 0
	for _, e := range events {
		payload := []byte("{}")
		if len(e.Payload) > 0 {
			var err error
			if payload, err = json.Marshal(e.Payload); err != nil {
				return n, err
			}
		}
		res, err := r.q.ExecContext(ctx, `INSERT INTO run_events (run_id, seq, kind, payload, created_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (run_id, seq) DO NOTHING`, e.RunID, e.Seq, e.Kind, string(payload), fmtTime(e.CreatedAt))
		if err != nil {
			return n, err
		}
		if k, _ := res.RowsAffected(); k > 0 {
			n++
		}
	}
	return n, nil
}

// ListRunEvents returns events of a run with seq > after, in order.
func (r *Repo) ListRunEvents(ctx context.Context, runID, after int64, limit int) ([]domain.RunEvent, error) {
	if limit <= 0 {
		limit = 10000
	}
	rows, err := r.q.QueryContext(ctx, `SELECT run_id, seq, kind, payload, created_at FROM run_events
		WHERE run_id = ? AND seq > ? ORDER BY seq LIMIT ?`, runID, after, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []domain.RunEvent{}
	for rows.Next() {
		var e domain.RunEvent
		var payload, at string
		if err := rows.Scan(&e.RunID, &e.Seq, &e.Kind, &payload, &at); err != nil {
			return nil, err
		}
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

// UpsertAgentSession records that a harness session was used for a task.
func (r *Repo) UpsertAgentSession(ctx context.Context, s domain.AgentSession) error {
	_, err := r.q.ExecContext(ctx, `INSERT INTO agent_sessions (task_id, harness, session_id, created_at, last_used_at)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT (task_id, harness, session_id) DO UPDATE SET last_used_at = excluded.last_used_at`,
		s.TaskID, string(s.Harness), s.SessionID, fmtTime(s.CreatedAt), fmtTime(s.LastUsedAt))
	return err
}

// ListAgentSessions returns sessions of a task, most recently used first.
func (r *Repo) ListAgentSessions(ctx context.Context, taskID int64) ([]domain.AgentSession, error) {
	rows, err := r.q.QueryContext(ctx, `SELECT task_id, harness, session_id, created_at, last_used_at FROM agent_sessions
		WHERE task_id = ? ORDER BY last_used_at DESC`, taskID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []domain.AgentSession{}
	for rows.Next() {
		var s domain.AgentSession
		var h, created, used string
		if err := rows.Scan(&s.TaskID, &h, &s.SessionID, &created, &used); err != nil {
			return nil, err
		}
		s.Harness = domain.Harness(h)
		if s.CreatedAt, err = parseTime(created); err != nil {
			return nil, err
		}
		if s.LastUsedAt, err = parseTime(used); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (r *Repo) queryRuns(ctx context.Context, q string, args ...any) ([]domain.Run, error) {
	rows, err := r.q.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []domain.Run{}
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *run)
	}
	return out, rows.Err()
}

func scanRun(s scanner) (*domain.Run, error) {
	var run domain.Run
	var kind, harness, state, created, switchTo string
	var cost sql.NullFloat64
	var lease, started, finished sql.NullString
	var stop int
	if err := s.Scan(&run.ID, &run.TaskID, &kind, &harness, &state, &run.Reason, &run.Message, &run.Prompt,
		&run.ResumeSession, &run.RunnerName, &run.AgentSessionID, &run.Summary, &cost, &lease, &stop,
		&created, &started, &finished, &switchTo, &run.SwitchMessage); err != nil {
		return nil, err
	}
	run.Kind, run.Harness, run.State = domain.RunKind(kind), domain.Harness(harness), domain.RunState(state)
	run.SwitchTo = domain.Harness(switchTo)
	run.StopRequested = stop == 1
	if cost.Valid {
		c := cost.Float64
		run.CostUSD = &c
	}
	var err error
	if run.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	if run.LeaseUntil, err = parseNullTime(lease); err != nil {
		return nil, err
	}
	if run.StartedAt, err = parseNullTime(started); err != nil {
		return nil, err
	}
	if run.FinishedAt, err = parseNullTime(finished); err != nil {
		return nil, err
	}
	return &run, nil
}
