package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/NuclearAPK/task-board/internal/domain"
)

func openTemp(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sub", "tb.db")
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, path
}

func newTask(title string) *domain.Task {
	now := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	return &domain.Task{Title: title, Status: domain.StatusBacklog, CreatedAt: now, UpdatedAt: now}
}

func TestTaskCRUD(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	r := s.Repo()

	task := newTask("Write store")
	task.JiraKey = "ABC-1"
	if err := r.InsertTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if task.ID != 1 || task.Key != "TB-1" {
		t.Fatalf("id/key: %d %s", task.ID, task.Key)
	}

	got, err := r.GetTask(ctx, task.ID)
	if err != nil || got.Title != "Write store" || got.JiraKey != "ABC-1" || got.ClosedAt != nil {
		t.Fatalf("get: %+v %v", got, err)
	}

	now := time.Now().UTC()
	if err := got.SetStatus(domain.StatusDone, now); err != nil {
		t.Fatal(err)
	}
	got.UpdatedAt = now
	if err := r.UpdateTask(ctx, got); err != nil {
		t.Fatal(err)
	}
	again, _ := r.GetTask(ctx, task.ID)
	if again.Status != domain.StatusDone || again.ClosedAt == nil || !again.ClosedAt.Equal(now) {
		t.Fatalf("update: %+v", again)
	}

	if _, err := r.GetTask(ctx, 999); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("want not found, got %v", err)
	}
	ghost := newTask("x")
	ghost.ID = 999
	if err := r.UpdateTask(ctx, ghost); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("want not found on update, got %v", err)
	}
}

func TestListFilters(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	r := s.Repo()
	for i, title := range []string{"alpha 100%", "beta", "gamma"} {
		task := newTask(title)
		task.Project = "p1"
		task.Position = float64(3 - i)
		if i == 2 {
			task.Project = "p2"
			task.Status = domain.StatusInProgress
		}
		if err := r.InsertTask(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	all, _ := r.ListTasks(ctx, ListFilter{})
	if len(all) != 3 || all[0].Title != "beta" || all[2].Title != "gamma" {
		t.Fatalf("order: %v", titles(all))
	}
	p1, _ := r.ListTasks(ctx, ListFilter{Project: "p1"})
	if len(p1) != 2 {
		t.Fatalf("project filter: %v", titles(p1))
	}
	pct, _ := r.ListTasks(ctx, ListFilter{Text: "100%"})
	if len(pct) != 1 || pct[0].Title != "alpha 100%" {
		t.Fatalf("text filter: %v", titles(pct))
	}
	under, _ := r.ListTasks(ctx, ListFilter{Text: "_"})
	if len(under) != 0 {
		t.Fatalf("LIKE wildcard not escaped: %v", titles(under))
	}
	ip, _ := r.ListTasks(ctx, ListFilter{Status: domain.StatusInProgress})
	if len(ip) != 1 {
		t.Fatalf("status filter: %v", titles(ip))
	}
	if m, _ := r.MaxPosition(ctx, domain.StatusBacklog); m != 3 {
		t.Fatalf("max position %v", m)
	}
}

func TestSessionsAndEvents(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	r := s.Repo()
	task := newTask("t")
	if err := r.InsertTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	link := domain.SessionLink{TaskID: task.ID, Harness: "claude-code", SessionID: "s1", LinkedAt: time.Now()}
	if ok, err := r.LinkSession(ctx, link); !ok || err != nil {
		t.Fatalf("link: %v %v", ok, err)
	}
	if ok, _ := r.LinkSession(ctx, link); ok {
		t.Fatal("duplicate link must be ignored")
	}
	link.Harness = "codex"
	if ok, _ := r.LinkSession(ctx, link); !ok {
		t.Fatal("same session id in another harness must link")
	}
	ls, _ := r.ListSessions(ctx, task.ID)
	if len(ls) != 2 {
		t.Fatalf("sessions: %+v", ls)
	}
	ids, _ := r.FindTaskIDsBySession(ctx, "s1")
	if len(ids) != 1 || ids[0] != task.ID {
		t.Fatalf("find: %v", ids)
	}
	counts, _ := r.CountSessions(ctx)
	if counts[task.ID] != 2 {
		t.Fatalf("counts: %v", counts)
	}

	for _, k := range []domain.EventKind{domain.EventCreated, domain.EventNote} {
		e := &domain.Event{TaskID: task.ID, Kind: k, Actor: "codex", CreatedAt: time.Now(), Payload: map[string]any{"text": "hi"}}
		if err := r.AddEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	ev, _ := r.ListEvents(ctx, task.ID, 1)
	if len(ev) != 1 || ev[0].Kind != domain.EventNote || ev[0].Payload["text"] != "hi" {
		t.Fatalf("events: %+v", ev)
	}
}

func TestInTxRollback(t *testing.T) {
	ctx := context.Background()
	s, _ := openTemp(t)
	boom := errors.New("boom")
	err := s.InTx(ctx, func(r *Repo) error {
		if err := r.InsertTask(ctx, newTask("x")); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	all, _ := s.Repo().ListTasks(ctx, ListFilter{})
	if len(all) != 0 {
		t.Fatal("rollback failed")
	}
}

// AC-12: data survives restart.
func TestPersistence(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "tb.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	task := newTask("persist me")
	if err := s.Repo().InsertTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Repo().LinkSession(ctx, domain.SessionLink{TaskID: task.ID, Harness: "h", SessionID: "s", LinkedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := s.Repo().AddEvent(ctx, &domain.Event{TaskID: task.ID, Kind: domain.EventCreated, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	s2, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s2.Close() }()
	got, err := s2.Repo().GetTask(ctx, task.ID)
	if err != nil || got.Title != "persist me" {
		t.Fatalf("%+v %v", got, err)
	}
	ls, _ := s2.Repo().ListSessions(ctx, task.ID)
	ev, _ := s2.Repo().ListEvents(ctx, task.ID, 0)
	if len(ls) != 1 || len(ev) != 1 {
		t.Fatalf("links %d events %d", len(ls), len(ev))
	}
}

func titles(ts []domain.Task) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = t.Title
	}
	return out
}
