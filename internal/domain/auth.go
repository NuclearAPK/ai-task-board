package domain

import "time"

// TokenKind distinguishes personal API tokens from runner tokens.
type TokenKind string

// Token kinds.
const (
	TokenPersonal TokenKind = "personal"
	TokenRunner   TokenKind = "runner"
)

// Scope limits what a credential may do.
type Scope string

// Scopes. A web session has ScopeWrite.
const (
	ScopeRead   Scope = "read"
	ScopeWrite  Scope = "write"
	ScopeRunner Scope = "runner"
)

// APIToken is a stored token (the secret itself is never stored).
type APIToken struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	Kind       TokenKind  `json:"kind"`
	Scope      Scope      `json:"scope"`
	Hash       string     `json:"-"`
	RunnerName string     `json:"runner_name,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
}

// Active reports whether the token is not revoked.
func (t APIToken) Active() bool { return t.RevokedAt == nil }

// WebSession is a logged-in browser session (id stored as hash).
type WebSession struct {
	IDHash    string
	CSRFToken string
	CreatedAt time.Time
	LastSeen  time.Time
	ExpiresAt time.Time
}

// Error codes for authentication.
const (
	CodeUnauthorized = "unauthorized"
	CodeForbidden    = "forbidden"
)

// ErrUnauthorized is returned when credentials are missing or invalid.
var ErrUnauthorized = &Error{Code: CodeUnauthorized, Message: "authentication required"}

// ErrForbidden is returned when credentials lack the needed scope.
var ErrForbidden = &Error{Code: CodeForbidden, Message: "not allowed for this credential"}
