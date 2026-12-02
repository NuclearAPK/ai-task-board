package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
)

func TestPasswordHash(t *testing.T) {
	ctx := context.Background()
	r := openTemp(t).Repo()
	if _, ok, err := r.PasswordHash(ctx); ok || err != nil {
		t.Fatalf("fresh db must have no password: %v %v", ok, err)
	}
	now := time.Now()
	if err := r.SetPasswordHash(ctx, "h1", now); err != nil {
		t.Fatal(err)
	}
	if err := r.SetPasswordHash(ctx, "h2", now); err != nil {
		t.Fatal(err)
	}
	if h, ok, _ := r.PasswordHash(ctx); !ok || h != "h2" {
		t.Fatalf("got %q %v", h, ok)
	}
}

func TestSessions(t *testing.T) {
	ctx := context.Background()
	r := openTemp(t).Repo()
	now := time.Now().UTC()
	s := domain.WebSession{IDHash: "sid", CSRFToken: "c", CreatedAt: now, LastSeen: now, ExpiresAt: now.Add(time.Hour)}
	if err := r.CreateSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	got, err := r.GetSession(ctx, "sid")
	if err != nil || got.CSRFToken != "c" {
		t.Fatal(got, err)
	}
	later := now.Add(2 * time.Hour)
	if err := r.TouchSession(ctx, "sid", later, later.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteExpiredSessions(ctx, later); err != nil {
		t.Fatal(err)
	}
	if _, err := r.GetSession(ctx, "sid"); err != nil {
		t.Fatal("touched session must survive", err)
	}
	if err := r.DeleteExpiredSessions(ctx, later.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.GetSession(ctx, "sid"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatal("expired session must be gone", err)
	}
}

func TestTokens(t *testing.T) {
	ctx := context.Background()
	r := openTemp(t).Repo()
	now := time.Now().UTC()
	tok := &domain.APIToken{Name: "claude", Kind: domain.TokenPersonal, Scope: domain.ScopeWrite, Hash: "hash1", CreatedAt: now}
	if err := r.CreateToken(ctx, tok); err != nil || tok.ID == 0 {
		t.Fatal(tok, err)
	}
	got, err := r.TokenByHash(ctx, "hash1")
	if err != nil || got.Name != "claude" || got.Scope != domain.ScopeWrite {
		t.Fatal(got, err)
	}
	if err := r.TouchToken(ctx, tok.ID, now); err != nil {
		t.Fatal(err)
	}
	list, _ := r.ListTokens(ctx)
	if len(list) != 1 || list[0].LastUsedAt == nil {
		t.Fatalf("%+v", list)
	}
	if err := r.RevokeToken(ctx, tok.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := r.TokenByHash(ctx, "hash1"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatal("revoked token must not authenticate", err)
	}
	if err := r.RevokeToken(ctx, 999, now); domain.CodeOf(err) != domain.CodeNotFound {
		t.Fatal(err)
	}
	if err := r.CreateToken(ctx, &domain.APIToken{Name: "x", Kind: "bad", Scope: domain.ScopeRead, Hash: "h2", CreatedAt: now}); err == nil {
		t.Fatal("bad kind must be rejected by schema")
	}
}
