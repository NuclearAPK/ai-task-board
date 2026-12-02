package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
)

// testServer wires the guard around a mux with stub routes for each class.
func testServer(t *testing.T, loopback bool) (*httptest.Server, *Service) {
	t.Helper()
	svc := newSvc(t)
	g := NewGuard(svc, loopback, slog.New(slog.NewTextHandler(io.Discard, nil)))
	mux := http.NewServeMux()
	g.Handlers().Register(mux)
	ok := func(w http.ResponseWriter, r *http.Request) {
		p, _ := PrincipalFrom(r.Context())
		_, _ = io.WriteString(w, string(p.Kind)+":"+p.Name)
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") })
	mux.HandleFunc("GET /{$}", ok)
	mux.HandleFunc("GET /api/v1/tasks", ok)
	mux.HandleFunc("POST /api/v1/tasks", ok)
	mux.HandleFunc("POST /mcp", ok)
	mux.HandleFunc("POST /api/v1/runner/claim", ok)
	srv := httptest.NewServer(g.Middleware(mux))
	t.Cleanup(srv.Close)
	return srv, svc
}

type req struct {
	method, path, body string
	header             map[string]string
	cookie             *http.Cookie
}

func send(t *testing.T, srv *httptest.Server, q req) *http.Response {
	t.Helper()
	r, _ := http.NewRequest(q.method, srv.URL+q.path, bytes.NewBufferString(q.body))
	for k, v := range q.header {
		r.Header.Set(k, v)
	}
	if q.cookie != nil {
		r.AddCookie(q.cookie)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func setPassword(t *testing.T, svc *Service) {
	t.Helper()
	if err := svc.SetPassword(context.Background(), "long enough password"); err != nil {
		t.Fatal(err)
	}
}

func bearer(tok string) map[string]string { return map[string]string{"Authorization": "Bearer " + tok} }

// AC-A1
func TestLoginRequired(t *testing.T) {
	srv, svc := testServer(t, false)
	setPassword(t, svc)
	if resp := send(t, srv, req{method: "GET", path: "/healthz"}); resp.StatusCode != 200 {
		t.Fatal("healthz must be public", resp.StatusCode)
	}
	for _, q := range []req{{method: "GET", path: "/api/v1/tasks"}, {method: "POST", path: "/mcp"}, {method: "POST", path: "/api/v1/runner/claim"}} {
		resp := send(t, srv, q)
		if resp.StatusCode != 401 || resp.Header.Get("WWW-Authenticate") == "" {
			t.Errorf("%s %s: %d", q.method, q.path, resp.StatusCode)
		}
	}
	resp := send(t, srv, req{method: "GET", path: "/"})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login" {
		t.Fatalf("web must redirect to login: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
}

// AC-A2, AC-A3, AC-A5
func TestTokenScopes(t *testing.T) {
	ctx := context.Background()
	srv, svc := testServer(t, false)
	setPassword(t, svc)
	write, wt, _ := svc.CreateToken(ctx, "claude", domain.TokenPersonal, domain.ScopeWrite, "")
	read, _, _ := svc.CreateToken(ctx, "viewer", domain.TokenPersonal, domain.ScopeRead, "")
	runner, _, _ := svc.CreateToken(ctx, "ws", domain.TokenRunner, "", "workstation")

	cases := []struct {
		q    req
		want int
	}{
		{req{method: "POST", path: "/api/v1/tasks", header: bearer(write)}, 200},
		{req{method: "POST", path: "/mcp", header: bearer(write)}, 200},
		{req{method: "GET", path: "/api/v1/tasks", header: bearer(read)}, 200},
		{req{method: "POST", path: "/api/v1/tasks", header: bearer(read)}, 403},
		{req{method: "POST", path: "/mcp", header: bearer(read)}, 403},
		{req{method: "POST", path: "/api/v1/tasks", header: bearer(runner)}, 403},
		{req{method: "POST", path: "/api/v1/runner/claim", header: bearer(runner)}, 200},
		{req{method: "POST", path: "/api/v1/runner/claim", header: bearer(write)}, 403},
		{req{method: "GET", path: "/api/v1/auth/tokens", header: bearer(write)}, 403},
		{req{method: "GET", path: "/", header: bearer(write)}, 403},
		{req{method: "GET", path: "/api/v1/tasks", header: map[string]string{"Authorization": "Basic abc"}}, 401},
	}
	for i, c := range cases {
		if resp := send(t, srv, c.q); resp.StatusCode != c.want {
			t.Errorf("case %d %s %s: got %d want %d", i, c.q.method, c.q.path, resp.StatusCode, c.want)
		}
	}
	body, _ := io.ReadAll(send(t, srv, req{method: "POST", path: "/api/v1/runner/claim", header: bearer(runner)}).Body)
	if string(body) != "token:workstation" {
		t.Fatalf("runner principal name: %q", body)
	}

	if err := svc.RevokeToken(ctx, wt.ID); err != nil {
		t.Fatal(err)
	}
	if resp := send(t, srv, req{method: "POST", path: "/api/v1/tasks", header: bearer(write)}); resp.StatusCode != 401 {
		t.Fatal("revoked token must get 401", resp.StatusCode)
	}
}

// AC-A7 and the login/logout flow.
func TestSessionAndCSRF(t *testing.T) {
	srv, svc := testServer(t, false)
	setPassword(t, svc)

	if resp := send(t, srv, req{method: "POST", path: "/api/v1/auth/login", body: `{"password":"nope nope nope"}`}); resp.StatusCode != 401 {
		t.Fatal(resp.StatusCode)
	}
	resp := send(t, srv, req{method: "POST", path: "/api/v1/auth/login", body: `{"password":"long enough password"}`})
	if resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	var cookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == SessionCookie {
			cookie = c
		}
	}
	if cookie == nil || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("bad cookie %+v", cookie)
	}
	var out map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&out)
	csrf := out["csrf_token"]

	if r := send(t, srv, req{method: "GET", path: "/api/v1/tasks", cookie: cookie}); r.StatusCode != 200 {
		t.Fatal("session GET", r.StatusCode)
	}
	if r := send(t, srv, req{method: "POST", path: "/api/v1/tasks", cookie: cookie}); r.StatusCode != 403 {
		t.Fatal("POST without CSRF must be 403", r.StatusCode)
	}
	if r := send(t, srv, req{method: "POST", path: "/api/v1/tasks", cookie: cookie, header: map[string]string{CSRFHeader: "wrong"}}); r.StatusCode != 403 {
		t.Fatal("wrong CSRF must be 403", r.StatusCode)
	}
	if r := send(t, srv, req{method: "POST", path: "/api/v1/tasks", cookie: cookie, header: map[string]string{CSRFHeader: csrf}}); r.StatusCode != 200 {
		t.Fatal("POST with CSRF", r.StatusCode)
	}

	// Token management via session.
	r := send(t, srv, req{method: "POST", path: "/api/v1/auth/tokens", cookie: cookie, header: map[string]string{CSRFHeader: csrf}, body: `{"name":"codex","scope":"write"}`})
	var created struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(r.Body).Decode(&created)
	if r.StatusCode != 201 || !strings.HasPrefix(created.Token, TokenPrefix) {
		t.Fatal("create token", r.StatusCode, created)
	}
	listBody, _ := io.ReadAll(send(t, srv, req{method: "GET", path: "/api/v1/auth/tokens", cookie: cookie}).Body)
	if strings.Contains(string(listBody), created.Token) || strings.Contains(string(listBody), `"Hash"`) {
		t.Fatal("token list must not contain secrets")
	}

	if r := send(t, srv, req{method: "POST", path: "/api/v1/auth/logout", cookie: cookie, header: map[string]string{CSRFHeader: csrf}}); r.StatusCode != 200 {
		t.Fatal("logout", r.StatusCode)
	}
	if r := send(t, srv, req{method: "GET", path: "/api/v1/tasks", cookie: cookie}); r.StatusCode != 401 {
		t.Fatal("after logout", r.StatusCode)
	}
}

func TestLoginRateLimit(t *testing.T) {
	srv, svc := testServer(t, false)
	setPassword(t, svc)
	for range 5 {
		send(t, srv, req{method: "POST", path: "/api/v1/auth/login", body: `{"password":"bad bad bad"}`})
	}
	if r := send(t, srv, req{method: "POST", path: "/api/v1/auth/login", body: `{"password":"long enough password"}`}); r.StatusCode != 429 {
		t.Fatal("6th attempt must be rate limited", r.StatusCode)
	}
}

func TestLocalMode(t *testing.T) {
	srv, svc := testServer(t, true)
	if r := send(t, srv, req{method: "POST", path: "/api/v1/tasks"}); r.StatusCode != 200 {
		t.Fatal("loopback without password must allow", r.StatusCode)
	}
	if r := send(t, srv, req{method: "POST", path: "/api/v1/runner/claim"}); r.StatusCode != 403 {
		t.Fatal("runner endpoints disabled in local mode", r.StatusCode)
	}
	setPassword(t, svc)
	if r := send(t, srv, req{method: "POST", path: "/api/v1/tasks"}); r.StatusCode != 401 {
		t.Fatal("password set: local mode ends", r.StatusCode)
	}
}
