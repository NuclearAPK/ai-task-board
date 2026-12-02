package auth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
)

// SessionCookie is the web session cookie name.
const SessionCookie = "tb_session"

// CSRFHeader carries the CSRF token on state-changing web requests.
const CSRFHeader = "X-CSRF-Token"

// PrincipalKind tells how a request was authenticated.
type PrincipalKind string

// Principal kinds.
const (
	PrincipalLocal   PrincipalKind = "local"   // loopback, no password configured
	PrincipalSession PrincipalKind = "session" // browser login
	PrincipalToken   PrincipalKind = "token"   // bearer token
)

// Principal is the authenticated caller.
type Principal struct {
	Kind    PrincipalKind
	Scope   domain.Scope
	Name    string // token name or runner name, for actor attribution
	Token   *domain.APIToken
	Session *domain.WebSession
}

type ctxKey struct{}

// PrincipalFrom returns the request principal, if any.
func PrincipalFrom(ctx context.Context) (*Principal, bool) {
	p, ok := ctx.Value(ctxKey{}).(*Principal)
	return p, ok
}

// WithPrincipal stores p in ctx (used by tests and internal callers).
func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, ctxKey{}, p)
}

// Guard enforces authentication and scopes on every route (spec §5).
type Guard struct {
	svc      *Service
	loopback bool
	limiter  *RateLimiter
	log      *slog.Logger
}

// NewGuard creates a guard. loopback tells whether the server listens only on
// a loopback address; then a missing password means local-only mode.
func NewGuard(svc *Service, loopback bool, log *slog.Logger) *Guard {
	return &Guard{svc: svc, loopback: loopback, limiter: NewRateLimiter(5, time.Minute), log: log}
}

// routeClass groups paths by the access they need.
type routeClass int

const (
	routePublic  routeClass = iota // healthz, login page, login API, static assets of login
	routeWeb                       // board pages and static files
	routeAPI                       // /api/v1 task API
	routeMCP                       // /mcp
	routeAccount                   // /api/v1/auth/* except login: session or local only
	routeRunner                    // /api/v1/runner/*: runner tokens only
)

func classify(path string) routeClass {
	switch {
	case path == "/healthz", path == "/login", path == "/api/v1/auth/login",
		path == "/static/login.js", path == "/static/style.css":
		return routePublic
	case strings.HasPrefix(path, "/api/v1/runner/"):
		return routeRunner
	case strings.HasPrefix(path, "/api/v1/auth/"):
		return routeAccount
	case strings.HasPrefix(path, "/api/"):
		return routeAPI
	case path == "/mcp" || strings.HasPrefix(path, "/mcp/"):
		return routeMCP
	default:
		return routeWeb
	}
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// Middleware wraps next with authentication.
func (g *Guard) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		class := classify(r.URL.Path)
		if class == routePublic {
			next.ServeHTTP(w, r)
			return
		}
		p, err := g.authenticate(r)
		if err != nil {
			g.deny(w, r, class, err)
			return
		}
		if err := authorize(p, class, r); err != nil {
			g.deny(w, r, class, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), p)))
	})
}

func (g *Guard) authenticate(r *http.Request) (*Principal, error) {
	ctx := r.Context()
	if h := r.Header.Get("Authorization"); h != "" {
		plain, ok := strings.CutPrefix(h, "Bearer ")
		if !ok {
			return nil, domain.ErrUnauthorized
		}
		t, err := g.svc.AuthenticateToken(ctx, strings.TrimSpace(plain))
		if err != nil {
			return nil, err
		}
		name := t.Name
		if t.Kind == domain.TokenRunner {
			name = t.RunnerName
		}
		return &Principal{Kind: PrincipalToken, Scope: t.Scope, Name: name, Token: t}, nil
	}
	if c, err := r.Cookie(SessionCookie); err == nil && c.Value != "" {
		ws, err := g.svc.Session(ctx, c.Value)
		if err != nil {
			return nil, err
		}
		if !safeMethod(r.Method) {
			got := r.Header.Get(CSRFHeader)
			if got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(ws.CSRFToken)) != 1 {
				return nil, &domain.Error{Code: domain.CodeForbidden, Message: "missing or invalid CSRF token"}
			}
		}
		return &Principal{Kind: PrincipalSession, Scope: domain.ScopeWrite, Name: "web", Session: ws}, nil
	}
	set, err := g.svc.PasswordSet(ctx)
	if err != nil {
		return nil, err
	}
	if !set && g.loopback {
		return &Principal{Kind: PrincipalLocal, Scope: domain.ScopeWrite, Name: ""}, nil
	}
	return nil, domain.ErrUnauthorized
}

func authorize(p *Principal, class routeClass, r *http.Request) error {
	switch class {
	case routeRunner:
		if p.Scope != domain.ScopeRunner {
			if p.Kind == PrincipalLocal {
				return &domain.Error{Code: domain.CodeForbidden, Message: "runner endpoints are disabled until a password is set"}
			}
			return domain.ErrForbidden
		}
		return nil
	case routeAccount:
		if p.Kind == PrincipalToken {
			return &domain.Error{Code: domain.CodeForbidden, Message: "account endpoints need a web session"}
		}
		return nil
	case routeWeb:
		if p.Kind == PrincipalToken {
			return domain.ErrForbidden
		}
		return nil
	case routeMCP:
		if p.Scope != domain.ScopeWrite {
			return domain.ErrForbidden
		}
		return nil
	default: // routeAPI
		switch p.Scope {
		case domain.ScopeWrite:
			return nil
		case domain.ScopeRead:
			if safeMethod(r.Method) {
				return nil
			}
		}
		return domain.ErrForbidden
	}
}

func (g *Guard) deny(w http.ResponseWriter, r *http.Request, class routeClass, err error) {
	code := domain.CodeOf(err)
	if code == domain.CodeInternal {
		g.log.Error("auth failure", "err", err)
	}
	if class == routeWeb && code == domain.CodeUnauthorized && safeMethod(r.Method) {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	status := http.StatusInternalServerError
	msg := "internal error"
	switch code {
	case domain.CodeUnauthorized:
		status, msg = http.StatusUnauthorized, err.Error()
		w.Header().Set("WWW-Authenticate", `Bearer realm="ai-task-board"`)
	case domain.CodeForbidden:
		status, msg = http.StatusForbidden, err.Error()
	}
	writeError(w, status, code, msg)
}

// Handlers serves /api/v1/auth/*.
type Handlers struct {
	g *Guard
}

// Handlers returns account handlers bound to the guard.
func (g *Guard) Handlers() *Handlers { return &Handlers{g: g} }

// Register mounts account routes.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/auth/login", h.login)
	mux.HandleFunc("POST /api/v1/auth/logout", h.logout)
	mux.HandleFunc("GET /api/v1/auth/me", h.me)
	mux.HandleFunc("GET /api/v1/auth/tokens", h.listTokens)
	mux.HandleFunc("POST /api/v1/auth/tokens", h.createToken)
	mux.HandleFunc("DELETE /api/v1/auth/tokens/{id}", h.revokeToken)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func secureRequest(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func (h *Handlers) login(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if !h.g.limiter.Allow(ip) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", ErrRateLimited.Error())
		return
	}
	var in struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, domain.CodeValidation, "invalid JSON body")
		return
	}
	sid, csrf, err := h.g.svc.Login(r.Context(), in.Password)
	if err != nil {
		if errors.Is(err, domain.ErrUnauthorized) {
			h.g.limiter.Fail(ip)
			writeError(w, http.StatusUnauthorized, domain.CodeUnauthorized, "wrong password")
			return
		}
		h.g.deny(w, r, routeAccount, err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookie, Value: sid, Path: "/", HttpOnly: true, Secure: secureRequest(r),
		SameSite: http.SameSiteStrictMode, MaxAge: int(SessionIdle.Seconds()),
	})
	writeJSON(w, http.StatusOK, map[string]string{"csrf_token": csrf})
}

func (h *Handlers) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(SessionCookie); err == nil {
		_ = h.g.svc.Logout(r.Context(), c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: SessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (h *Handlers) me(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	set, err := h.g.svc.PasswordSet(r.Context())
	if err != nil {
		h.g.deny(w, r, routeAccount, err)
		return
	}
	out := map[string]any{"mode": p.Kind, "password_set": set}
	if p.Session != nil {
		out["csrf_token"] = p.Session.CSRFToken
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handlers) listTokens(w http.ResponseWriter, r *http.Request) {
	list, err := h.g.svc.ListTokens(r.Context())
	if err != nil {
		h.g.deny(w, r, routeAccount, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": list})
}

func (h *Handlers) createToken(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name       string           `json:"name"`
		Kind       domain.TokenKind `json:"kind"`
		Scope      domain.Scope     `json:"scope"`
		RunnerName string           `json:"runner_name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, domain.CodeValidation, "invalid JSON body")
		return
	}
	if in.Kind == "" {
		in.Kind = domain.TokenPersonal
	}
	plain, t, err := h.g.svc.CreateToken(r.Context(), in.Name, in.Kind, in.Scope, in.RunnerName)
	if err != nil {
		if domain.CodeOf(err) == domain.CodeValidation {
			writeError(w, http.StatusBadRequest, domain.CodeValidation, err.Error())
			return
		}
		h.g.deny(w, r, routeAccount, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"token": plain, "info": t})
}

func (h *Handlers) revokeToken(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, domain.CodeValidation, "invalid token id")
		return
	}
	if err := h.g.svc.RevokeToken(r.Context(), id); err != nil {
		if domain.CodeOf(err) == domain.CodeNotFound {
			writeError(w, http.StatusNotFound, domain.CodeNotFound, err.Error())
			return
		}
		h.g.deny(w, r, routeAccount, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": msg}})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
