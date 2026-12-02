package runner

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/NuclearAPK/ai-task-board/internal/api"
	"github.com/NuclearAPK/ai-task-board/internal/auth"
	"github.com/NuclearAPK/ai-task-board/internal/domain"
	"github.com/NuclearAPK/ai-task-board/internal/service"
	"github.com/NuclearAPK/ai-task-board/internal/store"
)

type testEnv struct {
	svc  *service.Service
	repo string
	cfg  *Config
}

func buildFake(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "fakeharness")
	if runtime.GOOS == "windows" {
		out += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", out, "./testdata/fakeharness")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake harness: %v\n%s", err, b)
	}
	return out
}

func newEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	heartbeatEvery, flushEvery, claimWait, retryDelay, minuteUnit, cleanupEvery =
		100*time.Millisecond, 50*time.Millisecond, 300*time.Millisecond, 100*time.Millisecond, time.Second, time.Hour
	api.ClaimWait = 300 * time.Millisecond

	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "tb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := service.New(st)
	authSvc := auth.New(st)
	_ = authSvc.SetPassword(ctx, "long enough password")
	tok, _, _ := authSvc.CreateToken(ctx, "ws", domain.TokenRunner, "", "ws")
	mux := http.NewServeMux()
	h := api.New(svc, log, "test")
	h.Register(mux)
	h.RegisterRunner(mux)
	srv := httptest.NewServer(auth.NewGuard(authSvc, false, log).Middleware(mux))
	t.Cleanup(srv.Close)

	repo := newRepo(t)
	cfg := &Config{BoardURL: srv.URL, Name: "ws",
		Harness: map[string]HarnessConfig{"claude-code": {Enabled: true, Command: buildFake(t)}},
		Repo:    []RepoConfig{{Path: repo}}}
	if err := cfg.normalize(func(string) string { return tok }); err != nil {
		t.Fatal(err)
	}
	return &testEnv{svc: svc, repo: repo, cfg: cfg}
}

func (e *testEnv) start(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = New(e.cfg, "test", slog.New(slog.NewTextHandler(io.Discard, nil))).Run(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })
}

func (e *testEnv) task(t *testing.T, desc string, repo string) *domain.Task {
	t.Helper()
	ctx := context.Background()
	task, err := e.svc.Create(ctx, service.CreateInput{Title: "fake task", Description: desc, RepoPath: repo}, "test")
	if err != nil {
		t.Fatal(err)
	}
	h := domain.HarnessClaude
	if _, err := e.svc.SetRunSettings(ctx, task.ID, service.RunSettings{Harness: &h}, "test"); err != nil {
		t.Fatal(err)
	}
	return task
}

func (e *testEnv) waitStatus(t *testing.T, id int64, want domain.Status) *service.TaskDetail {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		d, err := e.svc.Get(context.Background(), id, 0)
		if err == nil && d.Status == want {
			if run, _ := e.lastRun(id); run != nil && run.State.Terminal() {
				return d
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	d, _ := e.svc.Get(context.Background(), id, 0)
	t.Fatalf("task %d did not reach %s, now %s (summary %q)", id, want, d.Status, d.Summary)
	return nil
}

func (e *testEnv) lastRun(id int64) (*domain.Run, error) {
	runs, err := e.svc.Runs(context.Background(), id)
	if err != nil || len(runs) == 0 {
		return nil, err
	}
	return &runs[len(runs)-1], nil
}

// AC-B1, AC-B3, AC-B4, AC-B5, AC-B6, AC-B7 end to end with a fake harness.
func TestRunnerEndToEnd(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.start(t)
	task := e.task(t, "do it", e.repo)

	if _, err := e.svc.QueueRun(ctx, task.ID, "", service.RunOptions{}, "test"); err != nil {
		t.Fatal(err)
	}
	d := e.waitStatus(t, task.ID, domain.StatusDone)
	if d.Summary != "fake work" {
		t.Fatal("summary", d.Summary)
	}
	run, _ := e.lastRun(task.ID)
	if run.RunnerName != "ws" || run.AgentSessionID == "" || run.CostUSD == nil {
		t.Fatalf("%+v", run)
	}
	events, _ := e.svc.RunEvents(ctx, run.ID, 0, 0)
	var kinds []string
	for i, ev := range events {
		if ev.Seq != int64(i+1) {
			t.Fatal("events out of order")
		}
		kinds = append(kinds, ev.Kind)
		for _, v := range ev.Payload {
			if s, ok := v.(string); ok && strings.Contains(s, "ghp_") {
				t.Fatal("token was not redacted:", s)
			}
		}
	}
	if strings.Join(kinds, ",") != "agent_text,tool_call,tool_result,agent_text,result" {
		t.Fatal(kinds)
	}
	wt := WorktreePath(e.repo, task.Key)
	if b := git(t, wt, "rev-parse", "--abbrev-ref", "HEAD"); b != "tb/"+task.Key {
		t.Fatal("worktree branch", b)
	}
	if log := git(t, wt, "log", "--oneline", "-1"); !strings.Contains(log, "fake work") {
		t.Fatal("agent commit missing", log)
	}

	// Resume the same session with a reply that asks a question back.
	if _, err := e.svc.QueueRun(ctx, task.ID, "MODE:question please continue", service.RunOptions{}, "test"); err != nil {
		t.Fatal(err)
	}
	d = e.waitStatus(t, task.ID, domain.StatusWaiting)
	if d.Summary != "which option?" {
		t.Fatal(d.Summary)
	}
	resumed, _ := e.lastRun(task.ID)
	ev, _ := e.svc.RunEvents(ctx, resumed.ID, 0, 1)
	if resumed.Kind != domain.RunResume || ev[0].Payload["text"] != "resumed:"+run.AgentSessionID {
		t.Fatalf("resume must reuse session %s: %+v %+v", run.AgentSessionID, resumed, ev)
	}
}

// AC-B2
func TestRunnerPolicyRejects(t *testing.T) {
	e := newEnv(t)
	e.start(t)
	other := newRepo(t)
	task := e.task(t, "x", other)
	if _, err := e.svc.QueueRun(context.Background(), task.ID, "", service.RunOptions{}, "test"); err != nil {
		t.Fatal(err)
	}
	e.waitStatus(t, task.ID, domain.StatusWaiting)
	run, _ := e.lastRun(task.ID)
	if run.State != domain.RunFailed || run.Reason != domain.ReasonPolicyRejected {
		t.Fatalf("%+v", run)
	}
}

// AC-B8 and AC-B10
func TestRunnerStopAndTimeLimit(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.start(t)

	stopTask := e.task(t, "MODE:sleep", e.repo)
	_, _ = e.svc.QueueRun(ctx, stopTask.ID, "", service.RunOptions{}, "test")
	deadline := time.Now().Add(10 * time.Second)
	for {
		run, _ := e.lastRun(stopTask.ID)
		if run != nil && run.State == domain.RunRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("run did not start")
		}
		time.Sleep(50 * time.Millisecond)
	}
	start := time.Now()
	if err := e.svc.StopRun(ctx, stopTask.ID, "test"); err != nil {
		t.Fatal(err)
	}
	e.waitStatus(t, stopTask.ID, domain.StatusWaiting)
	if time.Since(start) > 10*time.Second {
		t.Fatal("stop took too long")
	}
	if run, _ := e.lastRun(stopTask.ID); run.State != domain.RunStopped {
		t.Fatalf("%+v", run)
	}

	limitTask := e.task(t, "MODE:sleep", e.repo)
	one := 1 // one minuteUnit = 1s in tests
	_, _ = e.svc.SetRunSettings(ctx, limitTask.ID, service.RunSettings{MaxMinutes: &one}, "test")
	_, _ = e.svc.QueueRun(ctx, limitTask.ID, "", service.RunOptions{}, "test")
	e.waitStatus(t, limitTask.ID, domain.StatusWaiting)
	if run, _ := e.lastRun(limitTask.ID); run.State != domain.RunFailed || run.Reason != domain.ReasonTimeLimit {
		t.Fatalf("%+v", run)
	}
}
