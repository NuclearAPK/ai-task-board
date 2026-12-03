package service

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

type fakeJira struct {
	key, body string
	err       error
}

func (f *fakeJira) AddComment(_ context.Context, key, body string) error {
	f.key, f.body = key, body
	return f.err
}

func simpleComment(summary string, t domain.Task, ls []domain.SessionLink) string {
	return summary + "|" + t.Branch + "|" + ls[0].SessionID
}

func newSvc(t *testing.T, opts ...Option) *Service {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "tb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return New(st, opts...)
}

func kinds(evs []domain.Event) string {
	var k []string
	for i := len(evs) - 1; i >= 0; i-- {
		k = append(k, string(evs[i].Kind))
	}
	return strings.Join(k, ",")
}

// AC-1
func TestCreateWithSession(t *testing.T) {
	ctx := context.Background()
	s := newSvc(t)
	task, err := s.Create(ctx, CreateInput{Title: " Build board ", Session: &SessionInput{Harness: "claude-code", SessionID: "s1"}}, "claude-code")
	if err != nil {
		t.Fatal(err)
	}
	if task.Key != "TB-1" || task.Status != domain.StatusBacklog || task.Title != "Build board" {
		t.Fatalf("%+v", task)
	}
	d, _ := s.Get(ctx, task.ID, 0)
	if len(d.Sessions) != 1 || kinds(d.Events) != "created,session_linked" {
		t.Fatalf("sessions %d events %s", len(d.Sessions), kinds(d.Events))
	}
}

// AC-11 at service level
func TestCreateValidation(t *testing.T) {
	ctx := context.Background()
	s := newSvc(t)
	bad := []CreateInput{
		{Title: ""},
		{Title: "x", JiraKey: "bad"},
		{Title: "x", Status: "nope"},
		{Title: "x", Session: &SessionInput{Harness: "h"}},
	}
	for i, in := range bad {
		if _, err := s.Create(ctx, in, "t"); domain.CodeOf(err) != domain.CodeValidation {
			t.Errorf("case %d: %v", i, err)
		}
	}
	all, _ := s.List(ctx, store.ListFilter{})
	if len(all) != 0 {
		t.Fatal("nothing must be created")
	}
}

// AC-2, AC-3
func TestLinkAndFind(t *testing.T) {
	ctx := context.Background()
	s := newSvc(t)
	task, _ := s.Create(ctx, CreateInput{Title: "t", Session: &SessionInput{Harness: "claude-code", SessionID: "a"}}, "claude-code")
	ok, err := s.LinkSession(ctx, task.ID, SessionInput{Harness: "codex", SessionID: "b"}, "codex")
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, _ := s.LinkSession(ctx, task.ID, SessionInput{Harness: "codex", SessionID: "b"}, "codex"); ok {
		t.Fatal("relink must be a no-op")
	}
	d, _ := s.Get(ctx, task.ID, 0)
	if len(d.Sessions) != 2 || d.Sessions[1].Harness != "codex" {
		t.Fatalf("%+v", d.Sessions)
	}
	found, _ := s.FindBySession(ctx, "b")
	if len(found) != 1 || found[0].ID != task.ID {
		t.Fatalf("%+v", found)
	}
	if _, err := s.LinkSession(ctx, 99, SessionInput{Harness: "x", SessionID: "y"}, "x"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatal(err)
	}
}

// AC-4, AC-5
func TestMove(t *testing.T) {
	ctx := context.Background()
	s := newSvc(t)
	a, _ := s.Create(ctx, CreateInput{Title: "a", Status: domain.StatusInProgress}, "t")
	b, _ := s.Create(ctx, CreateInput{Title: "b"}, "t")

	moved, err := s.Move(ctx, a.ID, domain.StatusDone, nil, "", "web")
	if err != nil || moved.ClosedAt == nil {
		t.Fatal(moved, err)
	}
	d, _ := s.Get(ctx, a.ID, 1)
	if d.Events[0].Kind != domain.EventMoved || d.Events[0].Actor != "web" {
		t.Fatalf("%+v", d.Events)
	}
	re, _ := s.Move(ctx, a.ID, domain.StatusInProgress, nil, "", "web")
	if re.ClosedAt != nil {
		t.Fatal("reopen must clear closed_at")
	}

	pos := 0.5
	if _, err := s.Move(ctx, b.ID, domain.StatusInProgress, &pos, "", "web"); err != nil {
		t.Fatal(err)
	}
	ip, _ := s.List(ctx, store.ListFilter{Status: domain.StatusInProgress})
	if len(ip) != 2 || ip[0].ID != b.ID {
		t.Fatalf("order %+v", ip)
	}
	if _, err := s.Move(ctx, a.ID, "x", nil, "", "web"); domain.CodeOf(err) != domain.CodeValidation {
		t.Fatal(err)
	}
	withSummary, _ := s.Move(ctx, a.ID, domain.StatusDone, nil, " shipped ", "mcp")
	if withSummary.Summary != "shipped" {
		t.Fatal("summary not stored", withSummary.Summary)
	}
}

func TestUpdateAndNote(t *testing.T) {
	ctx := context.Background()
	s := newSvc(t)
	task, _ := s.Create(ctx, CreateInput{Title: "t"}, "t")
	br, jk := "feature/x", "ABC-9"
	up, err := s.Update(ctx, task.ID, UpdateInput{Branch: &br, JiraKey: &jk}, "codex")
	if err != nil || up.Branch != br || up.JiraKey != jk {
		t.Fatal(up, err)
	}
	same, _ := s.Update(ctx, task.ID, UpdateInput{Branch: &br}, "codex")
	if same.Branch != br {
		t.Fatal("no-op update broke data")
	}
	bad := "nope"
	if _, err := s.Update(ctx, task.ID, UpdateInput{JiraKey: &bad}, "codex"); domain.CodeOf(err) != domain.CodeValidation {
		t.Fatal(err)
	}
	got, _ := s.Get(ctx, task.ID, 0)
	if got.JiraKey != jk {
		t.Fatal("invalid update must not persist")
	}
	if _, err := s.Note(ctx, task.ID, "  ", "codex"); domain.CodeOf(err) != domain.CodeValidation {
		t.Fatal(err)
	}
	if _, err := s.Note(ctx, task.ID, "step done", "codex"); err != nil {
		t.Fatal(err)
	}
	d, _ := s.Get(ctx, task.ID, 0)
	if kinds(d.Events) != "created,updated,note" {
		t.Fatal(kinds(d.Events))
	}
}

func TestJiraReport(t *testing.T) {
	ctx := context.Background()
	fixed := func() time.Time { return time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC) }

	// AC-7
	off := newSvc(t)
	task, _ := off.Create(ctx, CreateInput{Title: "t", JiraKey: "ABC-1"}, "t")
	if err := off.JiraReport(ctx, task.ID, "done", "t"); !errors.Is(err, domain.ErrJiraNotConfigured) {
		t.Fatal(err)
	}

	fj := &fakeJira{}
	s := newSvc(t, WithJira(fj, simpleComment), WithClock(fixed))
	sess := &SessionInput{Harness: "codex", SessionID: "s9"}
	noKey, _ := s.Create(ctx, CreateInput{Title: "t", Session: sess}, "t")
	// AC-8
	if err := s.JiraReport(ctx, noKey.ID, "done", "t"); !errors.Is(err, domain.ErrJiraKeyMissing) || fj.key != "" {
		t.Fatal(err)
	}

	// AC-6
	withKey, _ := s.Create(ctx, CreateInput{Title: "t", JiraKey: "ABC-123", Branch: "feat/y", Session: sess}, "t")
	if err := s.JiraReport(ctx, withKey.ID, "implemented X", "codex"); err != nil {
		t.Fatal(err)
	}
	if fj.key != "ABC-123" || fj.body != "implemented X|feat/y|s9" {
		t.Fatalf("%+v", fj)
	}
	d, _ := s.Get(ctx, withKey.ID, 1)
	if d.Events[0].Kind != domain.EventJiraCommentSent {
		t.Fatal(d.Events[0].Kind)
	}

	// AC-9
	fj.err = errors.New("jira: 403 Forbidden")
	err := s.JiraReport(ctx, withKey.ID, "again", "codex")
	if domain.CodeOf(err) != domain.CodeJiraRequestFailed {
		t.Fatal(err)
	}
	d, _ = s.Get(ctx, withKey.ID, 1)
	if d.Events[0].Kind != domain.EventJiraCommentFailed {
		t.Fatal(d.Events[0].Kind)
	}
}
