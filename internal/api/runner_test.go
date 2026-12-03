package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/NuclearAPK/ai-task-board/internal/auth"
	"github.com/NuclearAPK/ai-task-board/internal/domain"
	"github.com/NuclearAPK/ai-task-board/internal/service"
	"github.com/NuclearAPK/ai-task-board/internal/store"
)

type runnerEnv struct {
	srv    *httptest.Server
	svc    *service.Service
	runner string // plain runner token
	write  string // plain write token
}

func newRunnerEnv(t *testing.T) *runnerEnv {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "tb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := service.New(st)
	authSvc := auth.New(st)
	if err := authSvc.SetPassword(ctx, "long enough password"); err != nil {
		t.Fatal(err)
	}
	runnerTok, _, _ := authSvc.CreateToken(ctx, "ws", domain.TokenRunner, "", "ws")
	writeTok, _, _ := authSvc.CreateToken(ctx, "me", domain.TokenPersonal, domain.ScopeWrite, "")

	mux := http.NewServeMux()
	h := New(svc, log, "test")
	h.Register(mux)
	h.RegisterRunner(mux)
	h.RegisterRuns(mux)
	h.RegisterStream(mux)
	srv := httptest.NewServer(auth.NewGuard(authSvc, false, log).Middleware(mux))
	t.Cleanup(srv.Close)
	ClaimWait, claimPoll = 300*time.Millisecond, 20*time.Millisecond
	return &runnerEnv{srv: srv, svc: svc, runner: runnerTok, write: writeTok}
}

func (e *runnerEnv) call(t *testing.T, token, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, &buf)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestRunnerProtocol(t *testing.T) {
	ctx := context.Background()
	e := newRunnerEnv(t)

	code, _ := e.call(t, e.runner, "POST", "/api/v1/runner/register", map[string]any{"name": "spoofed", "version": "0.2", "harnesses": []string{"claude-code"}})
	if code != 200 {
		t.Fatal("register", code)
	}
	runners, _ := e.svc.Runners(ctx)
	if len(runners) != 1 || runners[0].Name != "ws" {
		t.Fatal("runner name must come from the token", runners)
	}

	// Empty queue: long-poll returns 204.
	if code, _ := e.call(t, e.runner, "POST", "/api/v1/runner/claim", map[string]any{"harnesses": []string{"claude-code"}}); code != 204 {
		t.Fatal("empty claim", code)
	}

	task, _ := e.svc.Create(ctx, service.CreateInput{Title: "t", RepoPath: "C:/repo"}, "me")
	setHarness(t, e.svc, task.ID, domain.HarnessClaude)
	run, err := e.svc.QueueRun(ctx, task.ID, "", service.RunOptions{}, "me")
	if err != nil {
		t.Fatal(err)
	}

	code, claimed := e.call(t, e.runner, "POST", "/api/v1/runner/claim", map[string]any{"harnesses": []string{"claude-code"}})
	if code != 200 || claimed["run"].(map[string]any)["id"].(float64) != float64(run.ID) {
		t.Fatal("claim", code, claimed)
	}
	base := "/api/v1/runner/runs/" + itoa(run.ID)
	if code, out := e.call(t, e.runner, "POST", base+"/heartbeat", nil); code != 200 || out["stop"] != false {
		t.Fatal("heartbeat", code, out)
	}
	ev := map[string]any{"events": []map[string]any{{"seq": 1, "kind": "agent_text", "payload": map[string]any{"text": "hi"}}}}
	if code, out := e.call(t, e.runner, "POST", base+"/events", ev); code != 200 || out["stored"].(float64) != 1 {
		t.Fatal("events", code, out)
	}
	if code, _ := e.call(t, e.runner, "POST", base+"/finish", map[string]any{"state": "done", "summary": "ok", "agent_session_id": "s1"}); code != 200 {
		t.Fatal("finish", code)
	}
	d, _ := e.svc.Get(ctx, task.ID, 0)
	if d.Status != domain.StatusDone || d.Summary != "ok" {
		t.Fatalf("%+v", d.Task)
	}

	// Board shows the active run on the card.
	if _, out := e.call(t, e.write, "GET", "/api/v1/tasks", nil); out["active_runs"] == nil {
		t.Fatal("active_runs missing", out)
	}

	// Run endpoints for the owner.
	if code, out := e.call(t, e.write, "POST", "/api/v1/tasks/TB-1/run", map[string]any{"message": "again"}); code != 201 || out["kind"] != "resume" {
		t.Fatal("run endpoint", code, out)
	}
	if code, _ := e.call(t, e.write, "POST", "/api/v1/tasks/TB-1/stop", nil); code != 200 {
		t.Fatal("stop endpoint", code)
	}
	if code, out := e.call(t, e.write, "POST", "/api/v1/tasks/TB-1/switch", map[string]any{"harness": "codex", "message": "go"}); code != 201 || out["kind"] != "switch" {
		t.Fatal("switch endpoint", code, out)
	}

	// Personal write token cannot use runner endpoints; runner token cannot use task API.
	if code, _ := e.call(t, e.write, "POST", "/api/v1/runner/claim", map[string]any{}); code != 403 {
		t.Fatal("write token on runner endpoint", code)
	}
	if code, _ := e.call(t, e.runner, "POST", "/api/v1/tasks", map[string]any{"title": "x"}); code != 403 {
		t.Fatal("runner token on task API", code)
	}
	if code, _ := e.call(t, e.runner, "POST", "/api/v1/runner/claim", map[string]any{"harnesses": []string{"emacs"}}); code != 400 {
		t.Fatal("unknown harness", code)
	}
}

func setHarness(t *testing.T, svc *service.Service, id int64, h domain.Harness) {
	t.Helper()
	if _, err := svc.SetRunSettings(context.Background(), id, service.RunSettings{Harness: &h}, "test"); err != nil {
		t.Fatal(err)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
