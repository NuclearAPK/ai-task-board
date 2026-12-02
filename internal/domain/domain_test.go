package domain

import (
	"strings"
	"testing"
	"time"
)

func TestSetStatusClosedAt(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	task := Task{Title: "x", Status: StatusInProgress}
	if err := task.SetStatus(StatusDone, now); err != nil {
		t.Fatal(err)
	}
	if task.ClosedAt == nil || !task.ClosedAt.Equal(now) {
		t.Fatalf("closed_at not set: %v", task.ClosedAt)
	}
	// AC-5: reopen clears closed_at.
	if err := task.SetStatus(StatusWaiting, now); err != nil {
		t.Fatal(err)
	}
	if task.ClosedAt != nil {
		t.Fatal("closed_at must be cleared on reopen")
	}
	if err := task.SetStatus("archived", now); CodeOf(err) != CodeValidation {
		t.Fatalf("want validation error, got %v", err)
	}
}

func TestValidate(t *testing.T) {
	ok := Task{Title: "Fix bug", Status: StatusBacklog, JiraKey: "ABC-123"}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := []Task{
		{Title: "  ", Status: StatusBacklog},
		{Title: strings.Repeat("я", 201), Status: StatusBacklog},
		{Title: "x", Status: StatusBacklog, JiraKey: "abc-1"},
		{Title: "x", Status: StatusBacklog, JiraKey: "ABC123"},
		{Title: "x", Status: "nope"},
	}
	for i, b := range bad {
		if CodeOf(b.Validate()) != CodeValidation {
			t.Errorf("case %d: want validation error", i)
		}
	}
	long := Task{Title: strings.Repeat("я", 200), Status: StatusBacklog}
	if err := long.Validate(); err != nil {
		t.Errorf("200 runes must pass: %v", err)
	}
}

func TestParseTaskKey(t *testing.T) {
	for in, want := range map[string]int64{"TB-7": 7, "tb-12": 12, "3": 3} {
		got, err := ParseTaskKey(in)
		if err != nil || got != want {
			t.Errorf("ParseTaskKey(%q)=%d,%v", in, got, err)
		}
	}
	for _, in := range []string{"", "TB-", "TB-0", "TB-x", "7a", "-1", "+5"} {
		if _, err := ParseTaskKey(in); err == nil {
			t.Errorf("ParseTaskKey(%q) want error", in)
		}
	}
	if TaskKey(7) != "TB-7" {
		t.Error("TaskKey")
	}
}

func TestSessionLinkValidate(t *testing.T) {
	if (SessionLink{Harness: "codex", SessionID: "s1"}).Validate() != nil {
		t.Error("valid link rejected")
	}
	if (SessionLink{SessionID: "s1"}).Validate() == nil || (SessionLink{Harness: "x"}).Validate() == nil {
		t.Error("invalid link accepted")
	}
}
