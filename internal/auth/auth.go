// Package auth implements the owner password, web sessions and API tokens.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
	"github.com/NuclearAPK/ai-task-board/internal/store"
)

// SessionIdle is how long a web session lives without activity.
const SessionIdle = 7 * 24 * time.Hour

// MinPasswordLen is the minimal owner password length.
const MinPasswordLen = 10

// TokenPrefix marks task-board tokens.
const TokenPrefix = "tb_"

// argon2id parameters (RFC 9106 second recommended option).
const (
	argonTime    = 3
	argonMemory  = 64 * 1024
	argonThreads = 2
	argonKeyLen  = 32
	saltLen      = 16
)

// HashPassword returns an encoded argon2id hash.
func HashPassword(password string) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// VerifyPassword checks password against an encoded argon2id hash.
func VerifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false
	}
	var m uint32
	var t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil {
		return false
	}
	b64 := base64.RawStdEncoding
	salt, err := b64.DecodeString(parts[4])
	if err != nil {
		return false
	}
	want, err := b64.DecodeString(parts[5])
	if err != nil {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, t, m, p, uint32(len(want))) //nolint:gosec // len of a 32-byte key
	return subtle.ConstantTimeCompare(got, want) == 1
}

const base62 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// randomString returns n random base62 characters.
func randomString(n int) (string, error) {
	var b strings.Builder
	limit := big.NewInt(int64(len(base62)))
	for range n {
		i, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return "", err
		}
		b.WriteByte(base62[i.Int64()])
	}
	return b.String(), nil
}

// HashSecret returns the hex SHA-256 of a token or session id.
func HashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// Service manages credentials.
type Service struct {
	store *store.Store
	now   func() time.Time
}

// New creates an auth service.
func New(st *store.Store) *Service {
	return &Service{store: st, now: func() time.Time { return time.Now().UTC() }}
}

// PasswordSet reports whether the owner password is configured.
func (s *Service) PasswordSet(ctx context.Context) (bool, error) {
	_, ok, err := s.store.Repo().PasswordHash(ctx)
	return ok, err
}

// SetPassword sets the owner password and signs out all web sessions.
func (s *Service) SetPassword(ctx context.Context, password string) error {
	if utf8.RuneCountInString(password) < MinPasswordLen {
		return domain.NewValidation("password must be at least %d characters", MinPasswordLen)
	}
	h, err := HashPassword(password)
	if err != nil {
		return err
	}
	return s.store.InTx(ctx, func(r *store.Repo) error {
		if err := r.SetPasswordHash(ctx, h, s.now()); err != nil {
			return err
		}
		return r.DeleteAllSessions(ctx)
	})
}

// Login checks the password and opens a session. It returns the session id
// (to put in a cookie) and the CSRF token.
func (s *Service) Login(ctx context.Context, password string) (sessionID, csrf string, err error) {
	h, ok, err := s.store.Repo().PasswordHash(ctx)
	if err != nil {
		return "", "", err
	}
	if !ok || !VerifyPassword(h, password) {
		return "", "", domain.ErrUnauthorized
	}
	if sessionID, err = randomString(43); err != nil {
		return "", "", err
	}
	if csrf, err = randomString(43); err != nil {
		return "", "", err
	}
	now := s.now()
	err = s.store.Repo().CreateSession(ctx, domain.WebSession{
		IDHash: HashSecret(sessionID), CSRFToken: csrf, CreatedAt: now, LastSeen: now, ExpiresAt: now.Add(SessionIdle),
	})
	return sessionID, csrf, err
}

// Session validates a session id, extends it, and returns it.
func (s *Service) Session(ctx context.Context, sessionID string) (*domain.WebSession, error) {
	if sessionID == "" {
		return nil, domain.ErrUnauthorized
	}
	r := s.store.Repo()
	ws, err := r.GetSession(ctx, HashSecret(sessionID))
	if err != nil {
		return nil, err
	}
	now := s.now()
	if !now.Before(ws.ExpiresAt) {
		_ = r.DeleteSession(ctx, ws.IDHash)
		return nil, domain.ErrUnauthorized
	}
	// Touch at most once a minute to keep writes low.
	if now.Sub(ws.LastSeen) > time.Minute {
		ws.LastSeen, ws.ExpiresAt = now, now.Add(SessionIdle)
		if err := r.TouchSession(ctx, ws.IDHash, ws.LastSeen, ws.ExpiresAt); err != nil {
			return nil, err
		}
	}
	return ws, nil
}

// Logout deletes a session.
func (s *Service) Logout(ctx context.Context, sessionID string) error {
	return s.store.Repo().DeleteSession(ctx, HashSecret(sessionID))
}

// CreateToken issues a token. The plain value is returned once and never stored.
func (s *Service) CreateToken(ctx context.Context, name string, kind domain.TokenKind, scope domain.Scope, runnerName string) (string, *domain.APIToken, error) {
	name = strings.TrimSpace(name)
	runnerName = strings.TrimSpace(runnerName)
	if name == "" {
		return "", nil, domain.NewValidation("token name is required")
	}
	switch kind {
	case domain.TokenPersonal:
		if scope != domain.ScopeRead && scope != domain.ScopeWrite {
			return "", nil, domain.NewValidation("personal token scope must be read or write")
		}
		runnerName = ""
	case domain.TokenRunner:
		scope = domain.ScopeRunner
		if runnerName == "" {
			runnerName = name
		}
	default:
		return "", nil, domain.NewValidation("unknown token kind %q", kind)
	}
	secret, err := randomString(43)
	if err != nil {
		return "", nil, err
	}
	plain := TokenPrefix + secret
	t := &domain.APIToken{Name: name, Kind: kind, Scope: scope, Hash: HashSecret(plain), RunnerName: runnerName, CreatedAt: s.now()}
	if err := s.store.Repo().CreateToken(ctx, t); err != nil {
		return "", nil, err
	}
	return plain, t, nil
}

// AuthenticateToken resolves a bearer token.
func (s *Service) AuthenticateToken(ctx context.Context, plain string) (*domain.APIToken, error) {
	if !strings.HasPrefix(plain, TokenPrefix) {
		return nil, domain.ErrUnauthorized
	}
	r := s.store.Repo()
	t, err := r.TokenByHash(ctx, HashSecret(plain))
	if err != nil {
		return nil, err
	}
	now := s.now()
	if t.LastUsedAt == nil || now.Sub(*t.LastUsedAt) > time.Minute {
		_ = r.TouchToken(ctx, t.ID, now)
	}
	return t, nil
}

// ListTokens returns all tokens without secrets.
func (s *Service) ListTokens(ctx context.Context) ([]domain.APIToken, error) {
	return s.store.Repo().ListTokens(ctx)
}

// RevokeToken revokes a token by id.
func (s *Service) RevokeToken(ctx context.Context, id int64) error {
	return s.store.Repo().RevokeToken(ctx, id, s.now())
}

// RateLimiter allows a fixed number of events per key per window.
type RateLimiter struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	hits   map[string][]time.Time
	now    func() time.Time
}

// NewRateLimiter creates a limiter (spec: 5 failed logins per minute per IP).
func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	return &RateLimiter{limit: limit, window: window, hits: map[string][]time.Time{}, now: time.Now}
}

// ErrRateLimited is returned when too many attempts were made.
var ErrRateLimited = errors.New("too many attempts, try again later")

// Allow reports whether key may make another attempt.
func (l *RateLimiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.prune(key)) < l.limit
}

// Fail records a failed attempt for key.
func (l *RateLimiter) Fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.hits[key] = append(l.prune(key), l.now())
}

func (l *RateLimiter) prune(key string) []time.Time {
	cut := l.now().Add(-l.window)
	kept := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(l.hits, key)
		return nil
	}
	l.hits[key] = kept
	return kept
}
