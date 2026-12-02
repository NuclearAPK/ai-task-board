package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
)

// PasswordHash returns the owner's password hash; ok is false if not set.
func (r *Repo) PasswordHash(ctx context.Context) (hash string, ok bool, err error) {
	err = r.q.QueryRowContext(ctx, `SELECT password_hash FROM owner WHERE id = 1`).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return hash, err == nil, err
}

// SetPasswordHash stores or replaces the owner's password hash.
func (r *Repo) SetPasswordHash(ctx context.Context, hash string, now time.Time) error {
	_, err := r.q.ExecContext(ctx, `INSERT INTO owner (id, password_hash, updated_at) VALUES (1, ?, ?)
		ON CONFLICT (id) DO UPDATE SET password_hash = excluded.password_hash, updated_at = excluded.updated_at`,
		hash, fmtTime(now))
	return err
}

// CreateSession stores a web session.
func (r *Repo) CreateSession(ctx context.Context, s domain.WebSession) error {
	_, err := r.q.ExecContext(ctx, `INSERT INTO web_sessions (id_hash, csrf_token, created_at, last_seen, expires_at)
		VALUES (?, ?, ?, ?, ?)`, s.IDHash, s.CSRFToken, fmtTime(s.CreatedAt), fmtTime(s.LastSeen), fmtTime(s.ExpiresAt))
	return err
}

// GetSession loads a session by id hash; it returns ErrUnauthorized when missing.
func (r *Repo) GetSession(ctx context.Context, idHash string) (*domain.WebSession, error) {
	var s domain.WebSession
	var created, seen, expires string
	err := r.q.QueryRowContext(ctx, `SELECT id_hash, csrf_token, created_at, last_seen, expires_at
		FROM web_sessions WHERE id_hash = ?`, idHash).Scan(&s.IDHash, &s.CSRFToken, &created, &seen, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	if s.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	if s.LastSeen, err = parseTime(seen); err != nil {
		return nil, err
	}
	if s.ExpiresAt, err = parseTime(expires); err != nil {
		return nil, err
	}
	return &s, nil
}

// TouchSession extends a session.
func (r *Repo) TouchSession(ctx context.Context, idHash string, seen, expires time.Time) error {
	_, err := r.q.ExecContext(ctx, `UPDATE web_sessions SET last_seen = ?, expires_at = ? WHERE id_hash = ?`,
		fmtTime(seen), fmtTime(expires), idHash)
	return err
}

// DeleteSession removes a session (logout).
func (r *Repo) DeleteSession(ctx context.Context, idHash string) error {
	_, err := r.q.ExecContext(ctx, `DELETE FROM web_sessions WHERE id_hash = ?`, idHash)
	return err
}

// DeleteAllSessions removes every session (password change).
func (r *Repo) DeleteAllSessions(ctx context.Context) error {
	_, err := r.q.ExecContext(ctx, `DELETE FROM web_sessions`)
	return err
}

// DeleteExpiredSessions removes sessions expired before now.
func (r *Repo) DeleteExpiredSessions(ctx context.Context, now time.Time) error {
	_, err := r.q.ExecContext(ctx, `DELETE FROM web_sessions WHERE expires_at < ?`, fmtTime(now))
	return err
}

const tokenColumns = `id, name, kind, scope, token_hash, runner_name, created_at, last_used_at, revoked_at`

// CreateToken stores a token and sets its ID.
func (r *Repo) CreateToken(ctx context.Context, t *domain.APIToken) error {
	res, err := r.q.ExecContext(ctx, `INSERT INTO api_tokens (name, kind, scope, token_hash, runner_name, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`, t.Name, string(t.Kind), string(t.Scope), t.Hash, t.RunnerName, fmtTime(t.CreatedAt))
	if err != nil {
		return err
	}
	t.ID, err = res.LastInsertId()
	return err
}

// TokenByHash loads an active token; it returns ErrUnauthorized when missing or revoked.
func (r *Repo) TokenByHash(ctx context.Context, hash string) (*domain.APIToken, error) {
	t, err := scanToken(r.q.QueryRowContext(ctx, `SELECT `+tokenColumns+` FROM api_tokens WHERE token_hash = ?`, hash))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	if !t.Active() {
		return nil, domain.ErrUnauthorized
	}
	return t, nil
}

// ListTokens returns all tokens, newest first.
func (r *Repo) ListTokens(ctx context.Context) ([]domain.APIToken, error) {
	rows, err := r.q.QueryContext(ctx, `SELECT `+tokenColumns+` FROM api_tokens ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []domain.APIToken{}
	for rows.Next() {
		t, err := scanToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// RevokeToken marks a token revoked; it returns ErrNotFound for unknown ids.
func (r *Repo) RevokeToken(ctx context.Context, id int64, now time.Time) error {
	res, err := r.q.ExecContext(ctx, `UPDATE api_tokens SET revoked_at = COALESCE(revoked_at, ?) WHERE id = ?`, fmtTime(now), id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return &domain.Error{Code: domain.CodeNotFound, Message: "token not found"}
	}
	return nil
}

// TouchToken records the last use time.
func (r *Repo) TouchToken(ctx context.Context, id int64, now time.Time) error {
	_, err := r.q.ExecContext(ctx, `UPDATE api_tokens SET last_used_at = ? WHERE id = ?`, fmtTime(now), id)
	return err
}

func scanToken(s scanner) (*domain.APIToken, error) {
	var t domain.APIToken
	var kind, scope, created string
	var used, revoked sql.NullString
	if err := s.Scan(&t.ID, &t.Name, &kind, &scope, &t.Hash, &t.RunnerName, &created, &used, &revoked); err != nil {
		return nil, err
	}
	t.Kind, t.Scope = domain.TokenKind(kind), domain.Scope(scope)
	var err error
	if t.CreatedAt, err = parseTime(created); err != nil {
		return nil, err
	}
	if t.LastUsedAt, err = parseNullTime(used); err != nil {
		return nil, err
	}
	if t.RevokedAt, err = parseNullTime(revoked); err != nil {
		return nil, err
	}
	return &t, nil
}

func parseNullTime(s sql.NullString) (*time.Time, error) {
	if !s.Valid {
		return nil, nil
	}
	t, err := parseTime(s.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}
