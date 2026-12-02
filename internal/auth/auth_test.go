package auth

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
	"github.com/NuclearAPK/ai-task-board/internal/store"
)

func newSvc(t *testing.T) *Service {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "tb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return New(st)
}

func TestHashPassword(t *testing.T) {
	h, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$") || strings.Contains(h, "correct") {
		t.Fatalf("unexpected hash %q", h)
	}
	if !VerifyPassword(h, "correct horse battery") || VerifyPassword(h, "wrong") {
		t.Fatal("verify mismatch")
	}
	h2, _ := HashPassword("correct horse battery")
	if h == h2 {
		t.Fatal("salt must differ")
	}
	for _, bad := range []string{"", "plain", "$argon2i$v=19$m=1,t=1,p=1$a$b", "$argon2id$v=19$m=x$a$b"} {
		if VerifyPassword(bad, "x") {
			t.Errorf("must reject %q", bad)
		}
	}
}

func TestLoginAndSession(t *testing.T) {
	ctx := context.Background()
	s := newSvc(t)
	if ok, _ := s.PasswordSet(ctx); ok {
		t.Fatal("fresh db has no password")
	}
	if _, _, err := s.Login(ctx, "anything"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatal("login without password must fail", err)
	}
	if err := s.SetPassword(ctx, "short"); domain.CodeOf(err) != domain.CodeValidation {
		t.Fatal(err)
	}
	if err := s.SetPassword(ctx, "long enough password"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Login(ctx, "wrong password!"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatal(err)
	}
	sid, csrf, err := s.Login(ctx, "long enough password")
	if err != nil || len(sid) < 40 || csrf == "" {
		t.Fatal(sid, csrf, err)
	}
	ws, err := s.Session(ctx, sid)
	if err != nil || ws.CSRFToken != csrf {
		t.Fatal(ws, err)
	}

	// Expiry.
	s.now = func() time.Time { return time.Now().UTC().Add(SessionIdle + time.Hour) }
	if _, err := s.Session(ctx, sid); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatal("expired session accepted", err)
	}
	s.now = func() time.Time { return time.Now().UTC() }

	// Password change signs out everyone.
	sid2, _, _ := s.Login(ctx, "long enough password")
	if err := s.SetPassword(ctx, "another long password"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Session(ctx, sid2); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatal("session must end after password change", err)
	}

	sid3, _, _ := s.Login(ctx, "another long password")
	if err := s.Logout(ctx, sid3); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Session(ctx, sid3); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatal("logged out session accepted")
	}
}

func TestTokens(t *testing.T) {
	ctx := context.Background()
	s := newSvc(t)
	plain, tok, err := s.CreateToken(ctx, "claude", domain.TokenPersonal, domain.ScopeWrite, "")
	if err != nil || !strings.HasPrefix(plain, TokenPrefix) || tok.Hash == plain {
		t.Fatal(plain, tok, err)
	}
	got, err := s.AuthenticateToken(ctx, plain)
	if err != nil || got.ID != tok.ID {
		t.Fatal(got, err)
	}
	if _, err := s.AuthenticateToken(ctx, plain+"x"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatal(err)
	}
	if _, err := s.AuthenticateToken(ctx, "Bearer "+plain); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatal(err)
	}

	_, rt, err := s.CreateToken(ctx, "workstation", domain.TokenRunner, domain.ScopeWrite, "")
	if err != nil || rt.Scope != domain.ScopeRunner || rt.RunnerName != "workstation" {
		t.Fatal("runner token must get runner scope", rt, err)
	}
	if _, _, err := s.CreateToken(ctx, "x", domain.TokenPersonal, domain.ScopeRunner, ""); domain.CodeOf(err) != domain.CodeValidation {
		t.Fatal(err)
	}
	if _, _, err := s.CreateToken(ctx, " ", domain.TokenPersonal, domain.ScopeRead, ""); domain.CodeOf(err) != domain.CodeValidation {
		t.Fatal(err)
	}

	if err := s.RevokeToken(ctx, tok.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AuthenticateToken(ctx, plain); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatal("revoked token accepted")
	}
	list, _ := s.ListTokens(ctx)
	if len(list) != 2 {
		t.Fatal(list)
	}
}

func TestRateLimiter(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	l := NewRateLimiter(5, time.Minute)
	l.now = func() time.Time { return now }
	for range 5 {
		if !l.Allow("ip") {
			t.Fatal("must allow first 5")
		}
		l.Fail("ip")
	}
	if l.Allow("ip") {
		t.Fatal("6th attempt must be blocked")
	}
	if !l.Allow("other") {
		t.Fatal("other key must be allowed")
	}
	now = now.Add(61 * time.Second)
	if !l.Allow("ip") {
		t.Fatal("window must expire")
	}
}
